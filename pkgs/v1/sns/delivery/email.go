package delivery

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// SMTPOptions configures the email provider.
type SMTPOptions struct {
	// Host and Port of the SMTP server.
	Host string
	Port int
	// Username and Password authenticate with PLAIN auth (optional).
	Username string
	Password string
	// From is the sender address ("OpenSNS <no-reply@example.com>").
	From string
	// TLS selects the transport: "starttls" (default when the server offers
	// it), "tls" (implicit TLS, port 465) or "none".
	TLS string
	// InsecureSkipVerify disables certificate checks (development only).
	InsecureSkipVerify bool
}

// SMTP delivers email and email-json subscriptions.
type SMTP struct {
	opts SMTPOptions
}

// NewSMTP creates the email provider.
func NewSMTP(opts SMTPOptions) (*SMTP, error) {
	if opts.Host == "" || opts.From == "" {
		return nil, errors.New("smtp: host and from are required")
	}
	if _, err := mail.ParseAddress(opts.From); err != nil {
		return nil, fmt.Errorf("smtp: invalid from address: %w", err)
	}
	if opts.Port == 0 {
		opts.Port = 587
	}
	return &SMTP{opts: opts}, nil
}

// BuildEmail returns the RFC 5322 message for msg (exposed for tests).
func BuildEmail(from string, msg *Message) []byte {
	contentType := "text/plain; charset=UTF-8"
	if msg.Protocol == "email-json" {
		contentType = "application/json; charset=UTF-8"
	}
	subject := strings.NewReplacer("\r", " ", "\n", " ").Replace(msg.Subject)
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + msg.Target + "\r\n")
	b.WriteString("Subject: " + mime.QEncoding.Encode("UTF-8", subject) + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("Message-ID: <" + msg.MessageID + "@opensns>\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: " + contentType + "\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(msg.Body, "\r\n", "\n"), "\n", "\r\n"))
	return []byte(b.String())
}

// Deliver implements Provider.
func (s *SMTP) Deliver(ctx context.Context, msg *Message) error {
	to, err := mail.ParseAddress(msg.Target)
	if err != nil {
		return InvalidEndpoint("invalid email address %q", msg.Target)
	}
	from, _ := mail.ParseAddress(s.opts.From)
	addr := net.JoinHostPort(s.opts.Host, strconv.Itoa(s.opts.Port))
	tlsCfg := &tls.Config{ServerName: s.opts.Host, InsecureSkipVerify: s.opts.InsecureSkipVerify, MinVersion: tls.VersionTLS12} //nolint:gosec // opt-in.
	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	if s.opts.TLS == "tls" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	c, err := smtp.NewClient(conn, s.opts.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if s.opts.TLS != "tls" && s.opts.TLS != "none" {
		if ok, _ := c.Extension("STARTTLS"); ok {
			if err := c.StartTLS(tlsCfg); err != nil {
				return err
			}
		}
	}
	if s.opts.Username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.opts.Username, s.opts.Password, s.opts.Host)); err != nil {
			return Permanent(fmt.Errorf("smtp auth: %w", err))
		}
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(to.Address); err != nil {
		if strings.HasPrefix(err.Error(), "55") {
			return InvalidEndpoint("%v", err)
		}
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(BuildEmail(s.opts.From, msg)); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}
