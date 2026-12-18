// Copyright 2026 Benjamin Touchard (Kolapsis)
// SPDX-License-Identifier: LicenseRef-Maintenant-Commercial
// See internal/commercial/LICENSE.

package channels

import (
	"context"
	"crypto/tls"
	"fmt"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/kolapsis/maintenant/internal/trust"
)

const smtpTimeout = 30 * time.Second

// SMTPConfig holds SMTP connection parameters.
type SMTPConfig struct {
	Host     string
	Port     string
	Username string
	Password string
	From     string

	AllowPlaintext bool
}

const implicitTLSPort = "465"

// SMTPSender sends email notifications via SMTP, over implicit TLS on port 465 and STARTTLS elsewhere unless AllowPlaintext lets a server without it receive mail in clear.
type SMTPSender struct {
	cfg         SMTPConfig
	implicitTLS bool
}

// NewSMTPSender creates a new SMTPSender with the given configuration.
func NewSMTPSender(cfg SMTPConfig) *SMTPSender {
	return &SMTPSender{cfg: cfg, implicitTLS: cfg.Port == implicitTLSPort}
}

// Send delivers a plain-text email via SMTP, giving up when ctx ends or after smtpTimeout.
func (s *SMTPSender) Send(ctx context.Context, to, subject, textBody string) error {
	return s.SendHTML(ctx, to, subject, textBody, "")
}

// SendHTML sends textBody alone, or as the fallback of htmlBody when there is one.
func (s *SMTPSender) SendHTML(ctx context.Context, to, subject, textBody, htmlBody string) error {
	ctx, cancel := context.WithTimeout(ctx, smtpTimeout)
	defer cancel()
	addr := net.JoinHostPort(s.cfg.Host, s.cfg.Port)
	tlsCfg := trust.ClientTLSConfig()
	tlsCfg.ServerName = s.cfg.Host
	tlsCfg.InsecureSkipVerify = tlsCfg.RootCAs == nil && localHost(s.cfg.Host) // #nosec G402 -- local relay with a self-signed certificate

	var conn net.Conn
	var err error
	if s.implicitTLS {
		dialer := tls.Dialer{Config: tlsCfg}
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	} else {
		var dialer net.Dialer
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial: %w", err)
	}
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp deadline: %w", err)
	}

	c, err := smtp.NewClient(conn, s.cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp client: %w", err)
	}
	defer func(c *smtp.Client) {
		_ = c.Close()
	}(c)

	if !s.implicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		} else if !s.cfg.AllowPlaintext {
			return fmt.Errorf("smtp: %s does not offer STARTTLS; set MAINTENANT_SMTP_ALLOW_PLAINTEXT=true to send in clear", s.cfg.Host)
		}
	}

	// AUTH PLAIN if credentials are configured
	if s.cfg.Username != "" {
		auth := smtp.PlainAuth("", s.cfg.Username, s.cfg.Password, s.cfg.Host)
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
	}

	if err := c.Mail(s.cfg.From); err != nil {
		return fmt.Errorf("smtp MAIL FROM: %w", err)
	}
	if err := c.Rcpt(to); err != nil {
		return fmt.Errorf("smtp RCPT TO: %w", err)
	}

	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp DATA: %w", err)
	}

	msg := buildMIME(s.cfg.From, to, subject, textBody)
	if htmlBody != "" {
		msg = buildAlternativeMIME(s.cfg.From, to, subject, textBody, htmlBody)
	}
	if _, err := w.Write([]byte(msg)); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}

	_ = c.Quit()
	return nil
}

func localHost(host string) bool {
	// An IPv6 literal has no dot: test the address before the name.
	if ip := net.ParseIP(host); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate()
	}
	return !strings.Contains(host, ".")
}

func buildMIME(from, to, subject, body string) string {
	var b strings.Builder
	writeMIMEHeaders(&b, from, to, subject)
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(body)
	return b.String()
}

func buildAlternativeMIME(from, to, subject, text, html string) string {
	var b strings.Builder
	writeMIMEHeaders(&b, from, to, subject)
	w := multipart.NewWriter(&b)
	b.WriteString("Content-Type: multipart/alternative; boundary=" + w.Boundary() + "\r\n\r\n")
	for _, part := range []struct{ contentType, body string }{{"text/plain", text}, {"text/html", html}} {
		pw, _ := w.CreatePart(textproto.MIMEHeader{
			"Content-Type":              {part.contentType + "; charset=utf-8"},
			"Content-Transfer-Encoding": {"quoted-printable"},
		})
		qp := quotedprintable.NewWriter(pw)
		_, _ = qp.Write([]byte(part.body))
		_ = qp.Close()
	}
	_ = w.Close()
	return b.String()
}

func writeMIMEHeaders(b *strings.Builder, from, to, subject string) {
	b.WriteString("From: " + sanitizeHeader(from) + "\r\n")
	b.WriteString("To: " + sanitizeHeader(to) + "\r\n")
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", sanitizeHeader(subject)) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
}

// sanitizeHeader strips CR and LF from email header values to prevent injection.
func sanitizeHeader(s string) string {
	return strings.NewReplacer("\r", "", "\n", "").Replace(s)
}
