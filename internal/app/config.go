// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/kolapsis/maintenant/internal/ratelimit"
	"github.com/kolapsis/maintenant/internal/resource"
	"github.com/kolapsis/maintenant/internal/store"
)

// Config holds all application configuration parsed from environment variables.
type Config struct {
	// Server
	Addr    string
	BaseURL string

	// Database
	DBPath string
	// DatabaseURL is the operator-supplied PostgreSQL connection string.
	// Empty — the default and the only supported agent setup — means SQLite
	// on DBPath. It carries a password: never log or render it directly,
	// always through store.RedactDSN.
	DatabaseURL string
	Retention   RetentionConfig

	StateDir            string // empty keeps the historical per-file paths
	SQLiteSynchronous   string
	RequireStateDir     bool
	RequireExistingData bool

	// License
	LicenseKey string

	// SMTP
	SMTP SMTPConfig

	// MCP
	MCP MCPConfig

	// HTTP
	CORSOrigins        string
	MaxBodySize        int64
	MaxBodySizeInvalid string
	// TrustedProxies lists the CIDRs and addresses whose forwarded headers are
	// believed, comma-separated. Empty means no header is ever read.
	TrustedProxies string
	AllowedHosts   string

	// CACertFile is a PEM bundle appended to the system roots, so endpoints and
	// certificates signed by an internal PKI validate without disabling checks.
	CACertFile string

	// Branding
	OrgName string

	// Status page
	StatusURL string // public URL of the status page (e.g. https://status.example.com)

	// Kubernetes
	K8sNamespaces string
	K8sExcludeNS  string

	// Security
	SecurityScoreThreshold        int
	SecurityScoreThresholdInvalid string

	// ContainerDownAfter is how long a container must stay stopped before it
	// raises an alert. Zero disables the check.
	ContainerDownAfter time.Duration
	// ContainerDownAfterInvalid holds a rejected threshold verbatim, so a typo
	// stops startup instead of silently leaving the check off.
	ContainerDownAfterInvalid string

	// Telemetry
	DisableTelemetry bool

	DisableOSEOLRefresh bool

	ProxyLabels bool

	// Multi-host agent mode
	Mode      string // "embedded" | "server" | "agent"
	MultiHost MultiHostConfig

	// InvalidSettings lists the durations and counts replaced by their default because their value is not usable.
	InvalidSettings []InvalidSetting
	// MistypedBooleans lists the boolean variables read as false because their value is not a boolean.
	MistypedBooleans []InvalidSetting
	// RefusedBooleans lists the mistyped booleans whose true value restricts what the product does.
	RefusedBooleans []InvalidSetting

	// Dev
	AllowPrivateWebhooks bool

	// Runtime / logging (set via CLI flags; runtime override propagated to env)
	LogLevel string

	// Build info (injected via ldflags)
	Version      string
	Commit       string
	BuildDate    string
	PublicKeyB64 string
	DemoMode     bool
	DemoToken    string
}

// MultiHostConfig holds multi-server agent configuration.
type MultiHostConfig struct {
	GRPCPublicURL              string
	GRPCListen                 string
	AgentRateLimitPerSecond    int
	AgentStaleThresholdSeconds int
	// TLS (for mode=server)
	TLSCertFile  string
	TLSKeyFile   string
	InsecureGRPC bool // h2c mode — use only behind a trusted reverse proxy
	// Agent flags (for mode=agent)
	ServerURL                string
	EnrollmentToken          string
	RuntimeOverride          string
	Label                    string
	NodeName                 string
	InsecureSkipVerify       bool
	ServerFingerprint        string
	EmbeddedAgent            bool
	AgentSpoolMaxMemoryBytes int64
	AgentSpoolMaxDiskBytes   int64
	AgentSpoolMaxAgeSeconds  int64
	InvalidSpoolSettings     []InvalidSetting
}

// InvalidSetting is a configuration value that was rejected rather than
// replaced by its default.
type InvalidSetting struct {
	Name    string
	Raw     string
	Default string
}

func (m *MultiHostConfig) acceptSpoolSetting(env string) {
	kept := m.InvalidSpoolSettings[:0]
	for _, s := range m.InvalidSpoolSettings {
		if s.Name != env {
			kept = append(kept, s)
		}
	}
	m.InvalidSpoolSettings = kept
}

// RetentionConfig holds the tunable part of the retention cleanup. Zero values
// mean "use the store defaults".
type RetentionConfig struct {
	// Snapshots is how long raw resource samples are kept. The 24h range is the
	// longest one reading them, so 24h is the floor; longer ranges are served
	// from the hourly rollup and are unaffected.
	Snapshots time.Duration
	Interval  time.Duration
	BatchSize int
}

// SMTPConfig holds SMTP mail server configuration.
type SMTPConfig struct {
	Host     string
	Port     string
	Username string
	Password string
	From     string

	AllowPlaintext bool
}

// MCPConfig holds Model Context Protocol server configuration.
type MCPConfig struct {
	Enabled             bool
	ClientID            string
	ClientSecret        string
	AllowedRedirectURIs string
	// AllowUnauthenticated is the explicit opt-out for serving /mcp with no
	// OAuth at all; without it, MCP without credentials refuses to listen.
	AllowUnauthenticated bool
	ReadOnly             bool
	Socket               bool
}

// ErrMCPUnauthenticated refuses to expose an MCP server that answers to anyone.
// docs/security.md has the reverse proxy let /mcp through unauthenticated, so
// missing OAuth credentials do not degrade the protection — they remove it.
var ErrMCPUnauthenticated = errors.New(
	"MAINTENANT_MCP=true but MAINTENANT_MCP_CLIENT_ID/MAINTENANT_MCP_CLIENT_SECRET are unset: " +
		"/mcp is documented as bypassing the reverse-proxy auth, so it would serve containers, logs " +
		"and alerts to anyone reaching it. Set both, or set MAINTENANT_MCP_ALLOW_UNAUTHENTICATED=true " +
		"to accept that on a trusted network")

// ErrDatabaseURLInAgentMode refuses an external database in agent mode rather
// than ignoring the setting: the agent's local store is not negotiable
// (FR-003, FR-030), and a silently dropped connection string would read as
// accepted.
var ErrDatabaseURLInAgentMode = errors.New(
	"MAINTENANT_DATABASE_URL is set but --mode=agent")

// ValidateStorage refuses a storage configuration the mode cannot honour.
// The agent stores its state in SQLite, always (FR-003, FR-030); server and
// embedded both run the same server plane and accept an external database.
func (c Config) ValidateStorage() error {
	if _, err := store.NormalizeSynchronous(c.SQLiteSynchronous); err != nil {
		return fmt.Errorf("MAINTENANT_SQLITE_SYNCHRONOUS: %w", err)
	}
	if c.DatabaseURL == "" {
		return nil
	}
	if c.Mode == "agent" {
		return fmt.Errorf("%w: the agent always stores its state locally", ErrDatabaseURLInAgentMode)
	}
	if _, err := store.ParseDSN(c.DatabaseURL); err != nil {
		return err
	}
	return nil
}

// ErrTrustedProxies refuses a proxy list that does not parse.
var ErrTrustedProxies = errors.New(
	"MAINTENANT_TRUSTED_PROXIES is not a valid list: use comma-separated CIDRs or IP addresses such as 10.0.0.0/8,192.168.1.4")

// ParseTrustedProxies returns the prefixes whose forwarded headers are believed.
func (c Config) ParseTrustedProxies() ([]netip.Prefix, error) {
	prefixes, err := ratelimit.ParsePrefixes(c.TrustedProxies)
	if err != nil {
		return nil, fmt.Errorf("%w (%v)", ErrTrustedProxies, err)
	}
	return prefixes, nil
}

// ValidateProxies refuses a trusted-proxy list that would silently be ignored.
func (c Config) ValidateProxies() error {
	_, err := c.ParseTrustedProxies()
	return err
}

// ErrMaxBodySize refuses a request body cap that is not a positive number of bytes.
var ErrMaxBodySize = errors.New(
	"MAINTENANT_MAX_BODY_SIZE is not a valid size: use a positive whole number of bytes such as 1048576")

// ValidateBodySize refuses a request body cap that would silently be replaced by the 1 MiB default.
func (c Config) ValidateBodySize() error {
	switch {
	case c.MaxBodySize > 0:
		return nil
	case c.MaxBodySizeInvalid != "":
		return fmt.Errorf("%w (got %q)", ErrMaxBodySize, c.MaxBodySizeInvalid)
	default:
		return fmt.Errorf("%w (got %d)", ErrMaxBodySize, c.MaxBodySize)
	}
}

// ErrContainerDownAfter refuses a container-down threshold that does not parse.
var ErrContainerDownAfter = errors.New(
	"MAINTENANT_CONTAINER_DOWN_AFTER is not a valid duration: use a Go duration such as 5m, 30s or 1h30m")

// ErrSecurityScoreThreshold refuses a posture threshold that is not a score.
var ErrSecurityScoreThreshold = errors.New(
	"MAINTENANT_SECURITY_SCORE_THRESHOLD is not a valid score: use a whole number from 1 to 100, or 0 to disable the alert")

// parseScoreThreshold reads a posture score threshold, empty or 0 meaning no alert.
func parseScoreThreshold(raw string) (int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > 100 {
		return 0, fmt.Errorf("%w (got %q)", ErrSecurityScoreThreshold, raw)
	}
	return n, nil
}

// ValidateAlerting refuses an alerting configuration that would leave a check
// silently off.
func (c Config) ValidateAlerting() error {
	if c.ContainerDownAfterInvalid != "" {
		return fmt.Errorf("%w (got %q)", ErrContainerDownAfter, c.ContainerDownAfterInvalid)
	}
	if c.SecurityScoreThresholdInvalid != "" {
		return fmt.Errorf("%w (got %q)", ErrSecurityScoreThreshold, c.SecurityScoreThresholdInvalid)
	}
	return nil
}

const (
	DefaultAgentSpoolMaxMemoryBytes int64 = 16777216
	DefaultAgentSpoolMaxDiskBytes   int64 = 134217728
	DefaultAgentSpoolMaxAgeSeconds  int64 = 86400
)

// ErrAgentSpoolSetting refuses a spool budget that does not parse.
var ErrAgentSpoolSetting = errors.New(
	"agent spool setting is not a valid whole number of bytes or seconds: use a non-negative integer, or 0 to disable the spool")

func parseAgentSpoolSetting(raw string) (int64, error) {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w (got %q)", ErrAgentSpoolSetting, raw)
	}
	return n, nil
}

func envAgentSpoolSetting(key string, fallback int64, invalid *[]InvalidSetting) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := parseAgentSpoolSetting(raw)
	if err != nil {
		*invalid = append(*invalid, InvalidSetting{Name: key, Raw: raw})
		return fallback
	}
	return n
}

// ValidateAgentSpool refuses a spool budget that would silently be replaced by
// its default.
func (c Config) ValidateAgentSpool() error {
	var errs []error
	for _, s := range c.MultiHost.InvalidSpoolSettings {
		errs = append(errs, fmt.Errorf("%w (%s=%q)", ErrAgentSpoolSetting, s.Name, s.Raw))
	}
	return errors.Join(errs...)
}

// ErrMode refuses a mode the binary does not know.
var ErrMode = errors.New("MAINTENANT_MODE is not a known mode: use embedded, server or agent")

// ErrRestrictingBoolean refuses a mistyped boolean that would leave a restriction off.
var ErrRestrictingBoolean = errors.New(
	"boolean setting is not a recognised value, and reading it as false would leave off a restriction you asked for: use true or false")

// ValidateBooleans refuses a mistyped value on a boolean that closes an access or a network call.
func (c Config) ValidateBooleans() error {
	var errs []error
	for _, s := range c.RefusedBooleans {
		errs = append(errs, fmt.Errorf("%w (%s=%q)", ErrRestrictingBoolean, s.Name, s.Raw))
	}
	return errors.Join(errs...)
}

// ValidateMode refuses an unknown mode.
func (c Config) ValidateMode() error {
	switch c.Mode {
	case "embedded", "server", "agent":
		return nil
	}
	return fmt.Errorf("%w (got %q)", ErrMode, c.Mode)
}

// ValidateHTTP rejects a configuration that must not be served over HTTP.
func (c Config) ValidateHTTP() error {
	if c.MCP.Enabled && !c.MCP.AllowUnauthenticated &&
		(c.MCP.ClientID == "" || c.MCP.ClientSecret == "") {
		return ErrMCPUnauthenticated
	}
	if _, err := c.StatusHost(); err != nil {
		return err
	}
	return nil
}

// ErrGRPCTLSPair refuses half a keypair for the agent gRPC listener.
var ErrGRPCTLSPair = errors.New("agent gRPC TLS needs both a certificate and its key")

// ValidateGRPCTLS refuses a certificate without its key, or the reverse, rather than serving a self-signed certificate in their place.
func (c Config) ValidateGRPCTLS() error {
	switch {
	case c.MultiHost.TLSCertFile != "" && c.MultiHost.TLSKeyFile == "":
		return fmt.Errorf("%w: MAINTENANT_GRPC_TLS_CERT is set but MAINTENANT_GRPC_TLS_KEY is empty", ErrGRPCTLSPair)
	case c.MultiHost.TLSKeyFile != "" && c.MultiHost.TLSCertFile == "":
		return fmt.Errorf("%w: MAINTENANT_GRPC_TLS_KEY is set but MAINTENANT_GRPC_TLS_CERT is empty", ErrGRPCTLSPair)
	}
	return nil
}

// ErrDemoRuntime is returned when a demo build is pointed at anything but a remote Docker endpoint.
var ErrDemoRuntime = errors.New("demo mode only monitors a remote Docker endpoint: set DOCKER_HOST=tcp://host:port, and leave KUBERNETES_SERVICE_HOST and KUBECONFIG unset")

// ValidateDemo refuses a demo build that could reach a local Docker socket or a Kubernetes cluster.
func (c Config) ValidateDemo(getenv func(string) string) error {
	if !c.DemoMode {
		return nil
	}
	if !strings.HasPrefix(getenv("DOCKER_HOST"), "tcp://") ||
		getenv("KUBERNETES_SERVICE_HOST") != "" || getenv("KUBECONFIG") != "" {
		return ErrDemoRuntime
	}
	return nil
}

// DefaultAddr is the HTTP listen address used when MAINTENANT_ADDR is unset.
const DefaultAddr = "127.0.0.1:8080"

// ConfigFromEnv reads configuration from environment variables.
func ConfigFromEnv() Config {
	addr := envOr("MAINTENANT_ADDR", DefaultAddr)
	var mistyped, refused []InvalidSetting
	cfg := Config{
		Addr:        addr,
		BaseURL:     envOr("MAINTENANT_BASE_URL", "http://"+addr),
		DBPath:      envOr("MAINTENANT_DB", "./maintenant.db"),
		DatabaseURL: os.Getenv("MAINTENANT_DATABASE_URL"),

		StateDir:            os.Getenv("MAINTENANT_STATE_DIR"),
		SQLiteSynchronous:   os.Getenv("MAINTENANT_SQLITE_SYNCHRONOUS"),
		RequireStateDir:     parseTruthy(os.Getenv("MAINTENANT_REQUIRE_STATE_DIR")),
		RequireExistingData: parseTruthy(os.Getenv("MAINTENANT_REQUIRE_EXISTING_DATA")),

		LicenseKey: os.Getenv("MAINTENANT_LICENSE_KEY"),

		SMTP: SMTPConfig{
			Host:     os.Getenv("MAINTENANT_SMTP_HOST"),
			Port:     envOr("MAINTENANT_SMTP_PORT", "587"),
			Username: os.Getenv("MAINTENANT_SMTP_USERNAME"),
			Password: os.Getenv("MAINTENANT_SMTP_PASSWORD"),
			From:     envOr("MAINTENANT_SMTP_FROM", "maintenant@localhost"),

			AllowPlaintext: envBool("MAINTENANT_SMTP_ALLOW_PLAINTEXT", &mistyped),
		},

		MCP: MCPConfig{
			Enabled:              envBool("MAINTENANT_MCP", &mistyped),
			ClientID:             os.Getenv("MAINTENANT_MCP_CLIENT_ID"),
			ClientSecret:         os.Getenv("MAINTENANT_MCP_CLIENT_SECRET"),
			AllowedRedirectURIs:  os.Getenv("MAINTENANT_MCP_ALLOWED_REDIRECT_URIS"),
			AllowUnauthenticated: envBool("MAINTENANT_MCP_ALLOW_UNAUTHENTICATED", &mistyped),
			ReadOnly:             envBool("MAINTENANT_MCP_READ_ONLY", &refused),
			Socket:               envBool("MAINTENANT_MCP_SOCKET", &mistyped),
		},

		CORSOrigins:    os.Getenv("MAINTENANT_CORS_ORIGINS"),
		TrustedProxies: os.Getenv("MAINTENANT_TRUSTED_PROXIES"),
		AllowedHosts:   os.Getenv("MAINTENANT_ALLOWED_HOSTS"),
		CACertFile:     os.Getenv("MAINTENANT_CA_CERT"),

		OrgName:   envOr("MAINTENANT_ORGANISATION_NAME", "Maintenant"),
		DemoToken: os.Getenv("MAINTENANT_DEMO_TOKEN"),
		StatusURL: os.Getenv("MAINTENANT_STATUS_URL"),

		K8sNamespaces: os.Getenv("MAINTENANT_K8S_NAMESPACES"),
		K8sExcludeNS:  os.Getenv("MAINTENANT_K8S_EXCLUDE_NAMESPACES"),

		LogLevel: envOr("MAINTENANT_LOG_LEVEL", "info"),
	}

	threshold := os.Getenv("MAINTENANT_SECURITY_SCORE_THRESHOLD")
	if n, err := parseScoreThreshold(threshold); err != nil {
		cfg.SecurityScoreThresholdInvalid = strings.TrimSpace(threshold)
	} else {
		cfg.SecurityScoreThreshold = n
	}

	invalid := &cfg.InvalidSettings
	cfg.Retention = RetentionConfig{
		Snapshots: envDurationOr("MAINTENANT_RETENTION_SNAPSHOTS", resource.DefaultSnapshotRetention, invalid),
		Interval:  envDurationOr("MAINTENANT_RETENTION_INTERVAL", time.Hour, invalid),
		BatchSize: envIntOr("MAINTENANT_RETENTION_BATCH_SIZE", 1000, invalid),
	}
	// Read by internal/update from the environment: only checked here.
	envDurationOr("MAINTENANT_UPDATE_INTERVAL", 24*time.Hour, invalid)

	cfg.ContainerDownAfter, cfg.ContainerDownAfterInvalid = envOptionalDuration("MAINTENANT_CONTAINER_DOWN_AFTER")
	cfg.MaxBodySize, cfg.MaxBodySizeInvalid = envBodySize("MAINTENANT_MAX_BODY_SIZE", 1048576)

	cfg.DisableTelemetry = envBool("MAINTENANT_DISABLE_TELEMETRY", &refused)
	cfg.DisableOSEOLRefresh = envBool("MAINTENANT_DISABLE_OS_EOL_REFRESH", &refused)
	cfg.ProxyLabels = envBool("MAINTENANT_PROXY_LABELS", &mistyped)
	cfg.AllowPrivateWebhooks = envBool("MAINTENANT_ALLOW_PRIVATE_WEBHOOKS", &mistyped)

	cfg.Mode = strings.ToLower(strings.TrimSpace(os.Getenv("MAINTENANT_MODE")))
	if cfg.Mode == "" {
		cfg.Mode = "embedded"
	}

	cfg.MultiHost = MultiHostConfig{
		GRPCPublicURL:              os.Getenv("MAINTENANT_GRPC_URL"),
		GRPCListen:                 envOr("MAINTENANT_GRPC_LISTEN", "127.0.0.1:8443"),
		AgentRateLimitPerSecond:    envIntOr("MAINTENANT_AGENT_RATE_LIMIT_PER_SECOND", 1000, invalid),
		AgentStaleThresholdSeconds: envIntOr("MAINTENANT_AGENT_STALE_THRESHOLD_SECONDS", 60, invalid),
		TLSCertFile:                os.Getenv("MAINTENANT_GRPC_TLS_CERT"),
		TLSKeyFile:                 os.Getenv("MAINTENANT_GRPC_TLS_KEY"),
		InsecureGRPC:               envBool("MAINTENANT_GRPC_TLS_INSECURE", &mistyped),
		ServerURL:                  os.Getenv("MAINTENANT_SERVER"),
		EnrollmentToken:            os.Getenv("MAINTENANT_ENROLLMENT_TOKEN"),
		RuntimeOverride:            os.Getenv("MAINTENANT_RUNTIME"),
		Label:                      os.Getenv("MAINTENANT_LABEL"),
		NodeName:                   os.Getenv("MAINTENANT_NODE_NAME"),
		InsecureSkipVerify:         envBool("MAINTENANT_GRPC_INSECURE_SKIP_TLS_VERIFY", &mistyped),
		ServerFingerprint:          os.Getenv("MAINTENANT_GRPC_SERVER_FINGERPRINT"),
		EmbeddedAgent:              envBool("MAINTENANT_EMBEDDED_AGENT", &mistyped),
	}

	var invalidSpool []InvalidSetting
	cfg.MultiHost.AgentSpoolMaxMemoryBytes = envAgentSpoolSetting(
		"MAINTENANT_AGENT_SPOOL_MAX_MEMORY_BYTES", DefaultAgentSpoolMaxMemoryBytes, &invalidSpool)
	cfg.MultiHost.AgentSpoolMaxDiskBytes = envAgentSpoolSetting(
		"MAINTENANT_AGENT_SPOOL_MAX_DISK_BYTES", DefaultAgentSpoolMaxDiskBytes, &invalidSpool)
	cfg.MultiHost.AgentSpoolMaxAgeSeconds = envAgentSpoolSetting(
		"MAINTENANT_AGENT_SPOOL_MAX_AGE_SECONDS", DefaultAgentSpoolMaxAgeSeconds, &invalidSpool)
	cfg.MultiHost.InvalidSpoolSettings = invalidSpool
	cfg.MistypedBooleans = mistyped
	cfg.RefusedBooleans = refused

	return cfg
}

// envBodySize reads a positive byte count, returning the raw value instead when it is not one.
func envBodySize(key string, def int64) (int64, string) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def, ""
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0, raw
	}
	return n, ""
}

func envBool(key string, mistyped *[]InvalidSetting) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	switch strings.ToLower(raw) {
	case "", "1", "t", "true", "y", "yes", "on", "0", "f", "false", "n", "no", "off":
	default:
		*mistyped = append(*mistyped, InvalidSetting{Name: key, Raw: raw})
	}
	return parseTruthy(raw)
}

func parseTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "t", "true", "y", "yes", "on":
		return true
	default:
		return false
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envIntOr(key string, fallback int, invalid *[]InvalidSetting) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		*invalid = append(*invalid, InvalidSetting{Name: key, Raw: v, Default: strconv.Itoa(fallback)})
		return fallback
	}
	return n
}

// envOptionalDuration parses a duration whose absence is meaningful. It returns
// the rejected raw value rather than a fallback: for a threshold that switches
// a check on, falling back to "off" would read as accepted.
func envOptionalDuration(key string) (time.Duration, string) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return 0, ""
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, v
	}
	return d, ""
}

func envDurationOr(key string, fallback time.Duration, invalid *[]InvalidSetting) time.Duration {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		*invalid = append(*invalid, InvalidSetting{Name: key, Raw: v, Default: fallback.String()})
		return fallback
	}
	return d
}

// ErrStatusURL refuses a status page URL whose host name cannot be read.
var ErrStatusURL = errors.New("MAINTENANT_STATUS_URL must be an http or https URL with a host, such as https://status.example.com")

// StatusHost returns the lowercase host name of MAINTENANT_STATUS_URL, or "" when it is unset.
func (c Config) StatusHost() (string, error) {
	if c.StatusURL == "" {
		return "", nil
	}
	u, err := url.Parse(c.StatusURL)
	if err != nil {
		return "", fmt.Errorf("%w (%v)", ErrStatusURL, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return "", fmt.Errorf("%w (got %q)", ErrStatusURL, c.StatusURL)
	}
	return strings.ToLower(u.Hostname()), nil
}

// urlHostname returns the lowercase host name of raw, or "" when it has none.
func urlHostname(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// AllowedHostSet returns the host names the API and the dashboard answer to.
func (c Config) AllowedHostSet() map[string]struct{} {
	set := map[string]struct{}{"localhost": {}, "127.0.0.1": {}, "::1": {}}
	add := func(h string) bool {
		if h == "" || h == "0.0.0.0" || h == "::" {
			return false
		}
		set[h] = struct{}{}
		return true
	}
	add(hostname(c.Addr))
	explicit := false
	for _, entry := range strings.Split(c.AllowedHosts, ",") {
		if add(hostname(strings.TrimSpace(entry))) {
			explicit = true
		}
	}
	if !explicit {
		add(urlHostname(c.BaseURL))
		add(urlHostname(c.StatusURL))
	}
	return set
}
