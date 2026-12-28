// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: Apache-2.0

package alert

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/kolapsis/maintenant/internal/redact"
)

// Alert sources.
const (
	SourceContainer   = "container"
	SourceEndpoint    = "endpoint"
	SourceHeartbeat   = "heartbeat"
	SourceCertificate = "certificate"
	SourceResource    = "resource"
	SourceSecurity    = "security"
	SourceAgent       = "agent"
	SourceHost        = "host"
	SourceUpdate      = "update"
	SourceSwarm       = "swarm"
	SourceKubernetes  = "kubernetes"
)

var sources = []string{
	SourceContainer, SourceEndpoint, SourceHeartbeat, SourceCertificate, SourceResource, SourceUpdate,
	SourceSecurity, SourceAgent, SourceHost, SourceSwarm, SourceKubernetes,
}

// IsSource reports whether s is one of the sources an alert can carry.
func IsSource(s string) bool {
	return slices.Contains(sources, s)
}

var scopeEntityTypes = []string{
	"container", "endpoint", "heartbeat", "certificate", "agent",
	"swarm_service", "swarm_node", "workload", "pod", "node",
}

var scopeEntityTypesWithoutID = []string{"infrastructure", "swarm_cluster"}

func isScope(s string) bool {
	entityType, id, found := strings.Cut(s, ":")
	if slices.Contains(scopeEntityTypesWithoutID, entityType) {
		return found && id == ""
	}
	return id != "" && slices.Contains(scopeEntityTypes, entityType)
}

// ValidateTriggerFilters checks that the comma-separated filters of a trigger can match an alert, accepting as is the sources and scopes the stored trigger, nil on creation, already holds.
func ValidateTriggerFilters(severities, sourcesCSV, scopes string, stored *AlertTrigger) error {
	if err := ValidateSeverityFilter(severities); err != nil {
		return err
	}
	var storedSources, storedScopes string
	if stored != nil {
		storedSources, storedScopes = stored.FilterSources, stored.FilterScopes
	}
	for _, item := range splitCSV(sourcesCSV) {
		if !IsSource(item) && !containsCSV(storedSources, item) {
			return fmt.Errorf("field=filter_sources: %q is not a source (%s)", item, strings.Join(sources, ", "))
		}
	}
	for _, item := range splitCSV(scopes) {
		if !isScope(item) && !containsCSV(storedScopes, item) {
			return fmt.Errorf("field=filter_scopes: %q is not entity_type:entity_id (entity types: %s; %s take no id, as in %q)",
				item, strings.Join(scopeEntityTypes, ", "), strings.Join(scopeEntityTypesWithoutID, " and "), scopeEntityTypesWithoutID[0]+":")
		}
	}
	return nil
}

// Security alert types.
const (
	AlertTypeDangerousConfig  = "dangerous_configuration"
	AlertTypePostureThreshold = "posture_threshold"
)

// Alert statuses.
const (
	StatusActive   = "active"
	StatusResolved = "resolved"
	StatusSilenced = "silenced"
)

// Severity levels.
const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
	SeverityInfo     = "info"
)

// IsSeverity reports whether s is one of the severity levels the engine emits.
func IsSeverity(s string) bool {
	return s == SeverityCritical || s == SeverityWarning || s == SeverityInfo
}

// Delivery statuses.
const (
	DeliveryPending   = "pending"
	DeliveryDelivered = "delivered"
	DeliveryFailed    = "failed"
	DeliverySuspended = "suspended"
)

// Notification event types, what a delivery tells its channel.
const (
	EventFired          = "fired"
	EventSeverityRaised = "severity_raised"
	EventReminder       = "reminder"
	EventResolved       = "resolved"
)

// Event represents a unified alert event sent via Go channel from any monitoring service.
type Event struct {
	Source     string // "container", "endpoint", "heartbeat", "certificate", "resource"
	AlertType  string // source-specific type
	Severity   string // "critical", "warning", "info"
	IsRecover  bool   // true if this is a recovery event
	Renotify   bool   // a reminder: refresh and notify a live alert again, even at the same severity
	Message    string // human-readable description
	EntityType string // "container", "endpoint", "heartbeat", "certificate"
	EntityID   string // UUID of the referenced entity in its source table
	EntityName string // display name
	// EntityKey is an optional natural key that survives recreation of the
	// runtime object (e.g. compose:<project>/<service> instead of the Docker
	// SHA-derived id), so silence rules can target the same app across
	// container recreations. Empty when the source has no stable key.
	EntityKey string         // stable natural key of the entity, see container.StableEntityKey
	AgentID   string         // host the entity belongs to; empty means the local runtime
	Details   map[string]any // source-specific metadata
	Timestamp time.Time      // when condition was detected
}

// Alert represents a persisted alert record.
type Alert struct {
	ID             string     `json:"id"`
	Source         string     `json:"source"`
	AlertType      string     `json:"alert_type"`
	Severity       string     `json:"severity"`
	Status         string     `json:"status"`
	Message        string     `json:"message"`
	EntityType     string     `json:"entity_type"`
	EntityID       string     `json:"entity_id"`
	EntityName     string     `json:"entity_name"`
	EntityKey      string     `json:"entity_key,omitempty"`
	AgentID        string     `json:"agent_id"`
	Details        string     `json:"details"`
	ResolvedByID   *string    `json:"resolved_by_id"`
	FiredAt        time.Time  `json:"fired_at"`
	ResolvedAt     *time.Time `json:"resolved_at"`
	AcknowledgedAt *time.Time `json:"acknowledged_at,omitempty"`
	AcknowledgedBy string     `json:"acknowledged_by,omitempty"`
	EscalatedAt    *time.Time `json:"escalated_at,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	Notice         string     `json:"-"` // what an escalation prepended to Message
}

// NotificationChannel represents a configured delivery target.
// Channels are silent by default — they only receive alerts when referenced
// by an active AlertTrigger or by an EscalationLevel.
type NotificationChannel struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	URL     string `json:"url"`
	Headers string `json:"headers,omitempty"`
	// Secret holds the channel credential (a Telegram bot token, today). It is
	// tagged "-" and not omitempty: omitempty would still serialize a non-empty
	// token, which is exactly the value that must never leave the process.
	Secret string `json:"-"`
	// Config holds non-secret per-type settings as JSON, e.g. {"thread_id":"42"}.
	Config string `json:"config,omitempty"`
	// HasSecret is derived at scan time, never stored. It lets the interface show
	// "token on file" without receiving the token.
	HasSecret       bool      `json:"has_secret"`
	HasHeaders      bool      `json:"has_headers"`
	HasURLSecret    bool      `json:"has_url_secret"`
	Enabled         bool      `json:"enabled"`
	Health          string    `json:"health,omitempty"`
	Suspended       bool      `json:"suspended"`
	RequiredEdition string    `json:"required_edition,omitempty"` // derived from the running edition, never stored
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// AlertTrigger is a routing rule that maps an alert filter to one or more channels.
// Filters are stored as CSV strings; an empty filter matches anything.
// Filters are combined in AND between fields, OR within a field.
// FilterScopes needs the advanced filters capability (gated at the handler level).
type AlertTrigger struct {
	ID               string    `json:"id"`
	Name             string    `json:"name"`
	FilterSeverities string    `json:"filter_severities"`
	FilterSources    string    `json:"filter_sources"`
	FilterScopes     string    `json:"filter_scopes"`
	Enabled          bool      `json:"enabled"`
	NotifyOnResolve  bool      `json:"notify_on_resolve"`
	ChannelIDs       []string  `json:"channel_ids"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

// NotificationDelivery represents a delivery attempt record.
type NotificationDelivery struct {
	ID            string    `json:"id"`
	AlertID       string    `json:"alert_id"`
	ChannelID     string    `json:"channel_id"`
	EventType     string    `json:"event_type"`
	Status        string    `json:"status"`
	Attempts      int       `json:"attempts"`
	LastError     string    `json:"last_error,omitempty"`
	NextAttemptAt time.Time `json:"next_attempt_at"`
	Payload       *Alert    `json:"-"` // the alert exactly as notified
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// SilenceRule represents a time-bounded notification suppression.
type SilenceRule struct {
	ID         string  `json:"id"`
	EntityType string  `json:"entity_type,omitempty"`
	EntityID   *string `json:"entity_id,omitempty"`
	// EntityKey matches the alert event's stable natural key (alert.Event.EntityKey)
	// instead of the volatile entity_id, so the rule keeps covering the entity
	// after its runtime object is recreated (docker compose up --force-recreate,
	// swarm task replacement, ...).
	EntityKey       string     `json:"entity_key,omitempty"`
	Source          string     `json:"source,omitempty"`
	Reason          string     `json:"reason,omitempty"`
	StartsAt        time.Time  `json:"starts_at"`
	DurationSeconds int        `json:"duration_seconds"`
	ExpiresAt       time.Time  `json:"expires_at"`
	IsActive        bool       `json:"is_active"`
	CancelledAt     *time.Time `json:"cancelled_at,omitempty"`
	CreatedAt       time.Time  `json:"created_at"`
}

// ListAlertsOpts contains filter parameters for listing alerts.
type ListAlertsOpts struct {
	Source   string
	Severity string
	Status   string
	Before   *time.Time
	BeforeID string
	Limit    int
}

// Escalator manages Pro escalation policy execution.
type Escalator interface {
	EvaluateCycle(ctx context.Context) error
	OnAlertCreated(ctx context.Context, a *Alert) error
	OnAlertAcknowledged(ctx context.Context, alertID string, ack Acknowledgment) error
	OnAlertResolved(ctx context.Context, alertID string, resolvedAt time.Time) error
	OnEditionDowngraded(ctx context.Context) error
}

// Acknowledgment carries info about an alert ack event.
type Acknowledgment struct {
	By string
	At time.Time
}

// Acknowledger acknowledges an alert on behalf of every surface that offers it.
type Acknowledger interface {
	Acknowledge(ctx context.Context, id, by string) (*Alert, error)
}

// MaintenanceSuppressor checks if an alert should be suppressed during a maintenance window.
type MaintenanceSuppressor interface {
	IsSuppressed(ctx context.Context, source string, entityType string, entityID string) (bool, error)
}

// AlertStore defines the persistence interface for alerts.
type AlertStore interface {
	InsertAlert(ctx context.Context, a *Alert) (string, error)
	GetAlert(ctx context.Context, id string) (*Alert, error)
	ListAlerts(ctx context.Context, opts ListAlertsOpts) ([]*Alert, error)
	UpdateAlertStatus(ctx context.Context, id string, status string, resolvedAt *time.Time, resolvedByID *string) error
	// UpdateAlertOnEscalation refreshes a live alert to the latest event:
	// severity, message AND entity name/details, so an escalation never leaves a
	// record mixing two events' fields.
	UpdateAlertOnEscalation(ctx context.Context, id, severity, message, entityName, details string) error
	GetActiveAlert(ctx context.Context, source, alertType, entityType string, entityID string) (*Alert, error)
	ListActiveAlerts(ctx context.Context) ([]*Alert, error)
	// ListSilencedAlertsSince lists the silenced alerts fired at or after since, newest first.
	ListSilencedAlertsSince(ctx context.Context, since time.Time) ([]*Alert, error)
	DeleteInactiveAlertsOlderThan(ctx context.Context, before time.Time) (int64, error)
	AcknowledgeAlert(ctx context.Context, id string, by string, at time.Time) (bool, error)
	SetEscalatedAt(ctx context.Context, id string, at time.Time) error
	ListUnacknowledgedActiveAlerts(ctx context.Context) ([]*Alert, error)
}

// ChannelStore defines the persistence interface for notification channels.
type ChannelStore interface {
	InsertChannel(ctx context.Context, ch *NotificationChannel) (string, error)
	GetChannel(ctx context.Context, id string) (*NotificationChannel, error)
	ListChannels(ctx context.Context) ([]*NotificationChannel, error)
	UpdateChannel(ctx context.Context, ch *NotificationChannel) error
	DeleteChannel(ctx context.Context, id string) error
	GetChannelHealth(ctx context.Context, channelID string) (string, error)

	InsertDelivery(ctx context.Context, d *NotificationDelivery) (string, error)
	UpdateDelivery(ctx context.Context, d *NotificationDelivery) error
	ListDeliveriesByAlert(ctx context.Context, alertID string) ([]*NotificationDelivery, error)
}

// DeliveryQueue is the durable queue a ChannelStore keeps of its pending deliveries.
type DeliveryQueue interface {
	// ListDueDeliveries lists up to limit pending deliveries due at now, without those that wait behind a pending delivery of the same alert to the same channel, taking the oldest due of each channel in turn.
	ListDueDeliveries(ctx context.Context, now time.Time, limit int) ([]*NotificationDelivery, error)
	// ClaimDelivery holds the attempt due at d.NextAttemptAt until until, and reports false when d has moved on or waits behind an earlier delivery.
	ClaimDelivery(ctx context.Context, d *NotificationDelivery, until time.Time) (bool, error)
	// SettleDelivery records the outcome of the attempt claimed until claim, and reports false when that claim no longer holds.
	SettleDelivery(ctx context.Context, d *NotificationDelivery, claim time.Time) (bool, error)
	// DropDelivery deletes the delivery claimed until claim, and reports false when that claim no longer holds.
	DropDelivery(ctx context.Context, d *NotificationDelivery, claim time.Time) (bool, error)
}

// TriggerStore defines the persistence interface for AlertTrigger objects
// and their M:N relationship with channels.
type TriggerStore interface {
	InsertTrigger(ctx context.Context, t *AlertTrigger) (string, error)
	GetTrigger(ctx context.Context, id string) (*AlertTrigger, error)
	ListTriggers(ctx context.Context) ([]*AlertTrigger, error)
	ListEnabledTriggers(ctx context.Context) ([]*AlertTrigger, error)
	UpdateTrigger(ctx context.Context, t *AlertTrigger) error
	DeleteTrigger(ctx context.Context, id string) error
	ListChannelsForTrigger(ctx context.Context, triggerID string) ([]string, error)
	ListTriggersForChannel(ctx context.Context, channelID string) ([]*AlertTrigger, error)
}

// SilenceStore defines the persistence interface for silence rules.
type SilenceStore interface {
	InsertSilenceRule(ctx context.Context, rule *SilenceRule) (string, error)
	ListSilenceRules(ctx context.Context, activeOnly bool) ([]*SilenceRule, error)
	CancelSilenceRule(ctx context.Context, id string) error
	GetActiveSilenceRules(ctx context.Context) ([]*SilenceRule, error)
}

var errInvalidHeaders = errors.New("headers must be a JSON object of strings")

// Redact replaces header values by *** and cuts an HTTP destination after its host, for every read surface.
func (c *NotificationChannel) Redact() {
	c.HasSecret = c.Secret != ""
	headers, err := ParseHeaders(c.Headers)
	c.HasHeaders = err != nil || len(headers) > 0
	c.Headers = ""
	if len(headers) > 0 {
		for k := range headers {
			headers[k] = "***"
		}
		b, _ := json.Marshal(headers)
		c.Headers = string(b)
	}
	if strings.Contains(c.URL, "://") {
		c.URL = redact.URL(c.URL)
		c.HasURLSecret = true
	}
}

// ParseHeaders decodes a channel's headers field: empty means none; anything but a JSON object of strings is an error.
func ParseHeaders(s string) (map[string]string, error) {
	if s == "" {
		return nil, nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(s), &raw); err != nil || raw == nil {
		return nil, errInvalidHeaders
	}
	headers := make(map[string]string, len(raw))
	for k, v := range raw {
		var value string
		if strings.TrimSpace(k) == "" || len(v) == 0 || v[0] != '"' || json.Unmarshal(v, &value) != nil {
			return nil, errInvalidHeaders
		}
		headers[k] = value
	}
	return headers, nil
}
