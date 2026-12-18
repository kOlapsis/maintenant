// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: LicenseRef-Maintenant-Commercial
// See internal/commercial/LICENSE.

package channels

import (
	"context"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/kolapsis/maintenant/internal/alert"
	"github.com/kolapsis/maintenant/internal/event"
)

func exhaustedSecurityAlert() *alert.Alert {
	a := firedAlert()
	a.Source, a.EntityType, a.EntityName = "security", "container", "<b>traefik</b>"
	a.Notice = "Escalation exhausted after 1 level without acknowledgment, human action required"
	a.Message = a.Notice + ": 2 security issue(s) detected: Port exposed on all interfaces (25/tcp), Port exposed on all interfaces (443/tcp)"
	a.Details = `{"issues":["Port exposed on all interfaces (25/tcp)","Port exposed on all interfaces (443/tcp)"]}`
	return a
}

func TestEmailView_ExhaustedSecurityAlert(t *testing.T) {
	v := newEmailView(event.AlertFired, exhaustedSecurityAlert(), "https://mnt.example.com/")

	assert.Equal(t, "[prod] ALERT: 2 security issue(s) detected (unacknowledged)", v.subject("prod", event.AlertFired))

	text := v.text()
	assert.True(t, strings.HasPrefix(text, "Escalation exhausted after 1 level without acknowledgment, human action required.\n\n"))
	assert.Contains(t, text, "2 security issue(s) detected\n  - Port exposed on all interfaces (25/tcp)\n  - Port exposed on all interfaces (443/tcp)\n")
	assert.Contains(t, text, "Fired: 27 Aug 2026, 14:32 UTC\n")
	assert.Contains(t, text, "Open the alert: https://mnt.example.com/alerts/history?alert=a1\n")

	html := v.html()
	assert.Contains(t, html, "<li>Port exposed on all interfaces (25/tcp)</li>")
	assert.Contains(t, html, `href="https://mnt.example.com/alerts/history?alert=a1"`)
	assert.Contains(t, html, "&lt;b&gt;traefik&lt;/b&gt;")
	assert.NotContains(t, html, "<b>traefik</b>")
}

func TestEmailView_WithoutBaseURLHasNoLink(t *testing.T) {
	v := newEmailView(event.AlertFired, firedAlert(), "")

	assert.NotContains(t, v.text(), "Open the alert")
	assert.NotContains(t, v.html(), "Open the alert")
}

func TestEmailSender_SendsHTMLWithATextFallback(t *testing.T) {
	host, port, data, _ := smtpStub(t)
	s := &emailSender{smtp: NewSMTPSender(SMTPConfig{Host: host, Port: port, From: "maintenant@example.com", AllowPlaintext: true})}

	require.NoError(t, s.Send(context.Background(), &alert.NotificationChannel{Type: "email", URL: "ops@example.com"}, event.AlertFired, exhaustedSecurityAlert()))

	msg, err := mail.ReadMessage(strings.NewReader(data.String()))
	require.NoError(t, err)
	mediaType, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	require.NoError(t, err)
	require.Equal(t, "multipart/alternative", mediaType)

	var types []string
	mr := multipart.NewReader(msg.Body, params["boundary"])
	for {
		p, err := mr.NextRawPart()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		body, err := io.ReadAll(quotedprintable.NewReader(p))
		require.NoError(t, err)
		types = append(types, p.Header.Get("Content-Type"))
		assert.Contains(t, string(body), "Port exposed on all interfaces (443/tcp)")
	}
	assert.Equal(t, []string{"text/plain; charset=utf-8", "text/html; charset=utf-8"}, types)
}
