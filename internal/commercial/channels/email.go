// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: LicenseRef-Maintenant-Commercial
// See internal/commercial/LICENSE.

package channels

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/kolapsis/maintenant/internal/alert"
	"github.com/kolapsis/maintenant/internal/event"
)

const (
	defaultSubjectLabel = "maintenant"
	maxSubjectLabelLen  = 64
)

type emailConfig struct {
	SubjectLabel string `json:"subject_label"`
}

type emailSender struct {
	smtp    *SMTPSender
	baseURL string
}

func (s *emailSender) Ready() error {
	if s.smtp == nil {
		return errors.New("SMTP not configured")
	}
	return nil
}

func (s *emailSender) Send(ctx context.Context, ch *alert.NotificationChannel, eventType string, a *alert.Alert) error {
	v := newEmailView(eventType, a, s.baseURL)
	return s.smtp.SendHTML(ctx, ch.URL, v.subject(subjectLabel(ch), eventType), v.text(), v.html())
}

func (s *emailSender) RetryDelay(wait time.Duration, _ error) time.Duration { return wait }

func (s *emailSender) FailureMessage(error) string { return "email delivery failed after retries" }

func (s *emailSender) SendTest(ctx context.Context, ch *alert.NotificationChannel, _ *alert.Alert) (int, error) {
	err := s.smtp.Send(ctx, ch.URL, formatEmailSubject(subjectLabel(ch), "test", "Test notification"), "This is a test notification from maintenant.\n\nIf you received this email, your alert channel is configured correctly.")
	if err != nil {
		return 0, err
	}
	return 200, nil
}

func (s *emailSender) ValidateDestination(destination string) error {
	if _, err := mail.ParseAddress(destination); err != nil {
		return errors.New("invalid email address")
	}
	return nil
}

func (s *emailSender) ValidateCredentials(_, config string) error {
	if strings.TrimSpace(config) == "" {
		return nil
	}
	var cfg emailConfig
	if err := json.Unmarshal([]byte(config), &cfg); err != nil {
		return errors.New("config must be a JSON object")
	}
	if strings.IndexFunc(cfg.SubjectLabel, unicode.IsControl) >= 0 {
		return errors.New("subject label must not contain line breaks or control characters")
	}
	if utf8.RuneCountInString(strings.TrimSpace(cfg.SubjectLabel)) > maxSubjectLabelLen {
		return fmt.Errorf("subject label must be at most %d characters", maxSubjectLabelLen)
	}
	return nil
}

func subjectLabel(ch *alert.NotificationChannel) string {
	var cfg emailConfig
	if err := json.Unmarshal([]byte(ch.Config), &cfg); err != nil {
		return defaultSubjectLabel
	}
	if label := strings.TrimSpace(cfg.SubjectLabel); label != "" {
		return label
	}
	return defaultSubjectLabel
}

func formatEmailSubject(label, eventType, message string) string {
	prefix := "ALERT"
	if strings.Contains(eventType, "resolved") {
		prefix = "RESOLVED"
	} else if eventType == event.AlertAcknowledged {
		prefix = "ACKNOWLEDGED"
	} else if eventType == "test" {
		prefix = "TEST"
	}
	return fmt.Sprintf("[%s] %s: %s", label, prefix, message)
}

type emailCommand struct{ Label, Command string }

type emailView struct {
	State, Color     string
	Notice           string
	Entity, Kind     string
	Headline         string
	Issues           []string
	Severity, Source string
	Fired, Resolved  string
	Commands         []emailCommand
	URL              string
}

const emailTimeLayout = "2 Jan 2006, 15:04 UTC"

func newEmailView(eventType string, a *alert.Alert, baseURL string) emailView {
	v := emailView{
		State:    "Alert",
		Color:    "#475569",
		Notice:   a.Notice,
		Entity:   a.EntityName,
		Kind:     a.EntityType,
		Severity: a.Severity,
		Source:   a.Source,
		Fired:    a.FiredAt.UTC().Format(emailTimeLayout),
		URL:      alert.AlertURL(baseURL, a.ID),
	}
	switch {
	case strings.Contains(eventType, "resolved"):
		v.State, v.Color = "Resolved", "#15803d"
	case eventType == event.AlertAcknowledged:
		v.State, v.Color = "Acknowledged", "#1d4ed8"
	case a.Severity == alert.SeverityCritical:
		v.Color = "#b91c1c"
	case a.Severity == alert.SeverityWarning:
		v.Color = "#b45309"
	}
	if a.ResolvedAt != nil {
		v.Resolved = a.ResolvedAt.UTC().Format(emailTimeLayout)
	}

	details := alert.ParseAlertDetails(a.Details)
	v.Headline = a.Message
	if a.Notice != "" {
		v.Headline = strings.TrimPrefix(a.Message, a.Notice+": ")
	}
	if raw, ok := details["issues"].([]any); ok {
		issues := make([]string, 0, len(raw))
		for _, i := range raw {
			issues = append(issues, fmt.Sprint(i))
		}
		if head, ok := strings.CutSuffix(v.Headline, ": "+strings.Join(issues, ", ")); ok {
			v.Headline, v.Issues = head, issues
		}
	}
	if a.Source == "update" {
		for _, c := range []emailCommand{{"Update command", "update_command"}, {"Rollback command", "rollback_command"}} {
			if cmd, ok := details[c.Command].(string); ok && cmd != "" {
				v.Commands = append(v.Commands, emailCommand{c.Label, cmd})
			}
		}
	}
	return v
}

func (v emailView) subject(label, eventType string) string {
	subject := formatEmailSubject(label, eventType, v.Headline)
	if v.Notice != "" && v.State == "Alert" {
		subject += " (unacknowledged)"
	}
	return subject
}

func (v emailView) text() string {
	var b strings.Builder
	if v.Notice != "" {
		fmt.Fprintf(&b, "%s.\n\n", v.Notice)
	}
	fmt.Fprintf(&b, "%s: %s (%s)\n%s\n", v.State, v.Entity, v.Kind, v.Headline)
	for _, issue := range v.Issues {
		fmt.Fprintf(&b, "  - %s\n", issue)
	}
	fmt.Fprintf(&b, "\nSeverity: %s\nSource: %s\nFired: %s\n", v.Severity, v.Source, v.Fired)
	if v.Resolved != "" {
		fmt.Fprintf(&b, "Resolved: %s\n", v.Resolved)
	}
	for _, c := range v.Commands {
		fmt.Fprintf(&b, "\n%s:\n  %s\n", c.Label, c.Command)
	}
	if v.URL != "" {
		fmt.Fprintf(&b, "\nOpen the alert: %s\n", v.URL)
	}
	return b.String()
}

var emailHTML = template.Must(template.New("email").Parse(`<!DOCTYPE html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="margin:0;padding:24px 12px;background:#f1f5f9;font-family:-apple-system,'Segoe UI',Roboto,Helvetica,Arial,sans-serif;color:#0f172a;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:600px;margin:0 auto;background:#ffffff;border:1px solid #e2e8f0;border-radius:8px;border-top:4px solid {{.Color}};">
<tr><td style="padding:24px 28px;">
<div style="font-size:12px;font-weight:700;letter-spacing:.06em;text-transform:uppercase;color:{{.Color}};">{{.State}}{{if .Severity}} &middot; {{.Severity}}{{end}}</div>
<div style="margin-top:6px;font-size:20px;font-weight:700;line-height:1.3;">{{.Entity}} <span style="font-size:13px;font-weight:400;color:#64748b;">{{.Kind}}</span></div>
{{if .Notice}}<div style="margin-top:16px;padding:10px 12px;background:#f8fafc;border-left:3px solid {{.Color}};font-size:14px;line-height:1.5;">{{.Notice}}.</div>{{end}}
<p style="margin:16px 0 0;font-size:15px;line-height:1.5;">{{.Headline}}</p>
{{if .Issues}}<ul style="margin:8px 0 0;padding-left:20px;font-size:15px;line-height:1.6;">{{range .Issues}}<li>{{.}}</li>{{end}}</ul>{{end}}
{{range .Commands}}<div style="margin-top:16px;font-size:13px;color:#64748b;">{{.Label}}</div>
<pre style="margin:4px 0 0;padding:10px 12px;background:#0f172a;color:#e2e8f0;border-radius:6px;font-size:13px;white-space:pre-wrap;word-break:break-all;">{{.Command}}</pre>
{{end}}
<table role="presentation" cellpadding="0" cellspacing="0" style="margin-top:20px;font-size:13px;line-height:1.7;">
<tr><td style="padding-right:16px;color:#64748b;">Source</td><td>{{.Source}}</td></tr>
<tr><td style="padding-right:16px;color:#64748b;">Fired</td><td>{{.Fired}}</td></tr>
{{if .Resolved}}<tr><td style="padding-right:16px;color:#64748b;">Resolved</td><td>{{.Resolved}}</td></tr>{{end}}
</table>
{{if .URL}}<a href="{{.URL}}" style="display:inline-block;margin-top:24px;padding:10px 18px;background:#0f172a;color:#ffffff;font-size:14px;font-weight:600;text-decoration:none;border-radius:6px;">Open the alert</a>{{end}}
</td></tr>
</table>
<div style="max-width:600px;margin:12px auto 0;font-size:12px;color:#94a3b8;text-align:center;">Sent by Maintenant</div>
</body>
</html>
`))

func (v emailView) html() string {
	var b strings.Builder
	if err := emailHTML.Execute(&b, v); err != nil {
		return ""
	}
	return b.String()
}
