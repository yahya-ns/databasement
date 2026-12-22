// Package mail sends plain SMTP email using the global mail configuration.
package mail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config is the global SMTP configuration.
type Config struct {
	URL         string
	Host        string
	Port        int
	Username    string
	Password    string
	Scheme      string
	FromAddress string
	FromName    string
	Timeout     time.Duration
}

// Message is an outbound HTML email.
type Message struct {
	To      []string
	Subject string
	HTML    string
}

// Send delivers msg through the configured SMTP server.
func Send(ctx context.Context, cfg Config, msg Message) error {
	if len(msg.To) == 0 {
		return errors.New("mail: no recipients")
	}
	from := cfg.FromAddress
	if strings.TrimSpace(from) == "" {
		return errors.New("mail: DATABASEMENT_MAIL_FROM_ADDRESS is not configured")
	}
	if _, err := mail.ParseAddress(from); err != nil {
		return fmt.Errorf("mail: invalid from address: %w", err)
	}

	host, port, scheme, username, password, autoTLS, err := resolve(cfg)
	if err != nil {
		return err
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	tlsCfg := &tls.Config{ServerName: host}

	dialer := &net.Dialer{Timeout: timeout}
	var conn net.Conn
	if scheme == "smtps" {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, tlsCfg)
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("mail: connect %s: %w", addr, err)
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("mail: smtp handshake: %w", err)
	}
	defer client.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(timeout))
	}

	if scheme == "smtp" && autoTLS {
		if ok, _ := client.Extension("STARTTLS"); ok {
			if err := client.StartTLS(tlsCfg); err != nil {
				return fmt.Errorf("mail: starttls: %w", err)
			}
		}
	}
	if username != "" {
		auth := smtp.PlainAuth("", username, password, host)
		if err := client.Auth(auth); err != nil {
			return fmt.Errorf("mail: authenticate: %w", err)
		}
	}

	fromAddr := from
	if parsed, err := mail.ParseAddress(from); err == nil {
		fromAddr = parsed.Address
	}
	if err := client.Mail(fromAddr); err != nil {
		return fmt.Errorf("mail: MAIL FROM: %w", err)
	}
	for _, to := range msg.To {
		parsed, err := mail.ParseAddress(to)
		if err != nil {
			return fmt.Errorf("mail: invalid recipient %q", to)
		}
		if err := client.Rcpt(parsed.Address); err != nil {
			return fmt.Errorf("mail: RCPT TO: %w", err)
		}
	}
	wc, err := client.Data()
	if err != nil {
		return fmt.Errorf("mail: DATA: %w", err)
	}
	if _, err := wc.Write(buildMessage(cfg, msg)); err != nil {
		_ = wc.Close()
		return fmt.Errorf("mail: write message: %w", err)
	}
	if err := wc.Close(); err != nil {
		return fmt.Errorf("mail: finish message: %w", err)
	}
	return client.Quit()
}

// buildMessage renders an RFC 5322 HTML message with CRLF line endings.
func buildMessage(cfg Config, msg Message) []byte {
	var b strings.Builder
	from := mail.Address{Name: cfg.FromName, Address: cfg.FromAddress}
	b.WriteString("From: " + from.String() + "\r\n")
	b.WriteString("To: " + strings.Join(msg.To, ", ") + "\r\n")
	b.WriteString("Subject: " + mime.QEncoding.Encode("utf-8", msg.Subject) + "\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(msg.HTML, "\r\n", "\n"), "\n", "\r\n"))
	return []byte(b.String())
}

func resolve(cfg Config) (host string, port int, scheme, username, password string, autoTLS bool, err error) {
	autoTLS = true
	scheme = strings.ToLower(strings.TrimSpace(cfg.Scheme))
	if cfg.URL != "" {
		u, parseErr := url.Parse(cfg.URL)
		if parseErr != nil || u.Hostname() == "" {
			return "", 0, "", "", "", false, errors.New("mail: DATABASEMENT_MAIL_URL is invalid")
		}
		scheme = strings.ToLower(u.Scheme)
		host = u.Hostname()
		username, password = "", ""
		if u.User != nil {
			username = u.User.Username()
			password, _ = u.User.Password()
		}
		if p, _ := strconv.Atoi(u.Port()); p > 0 {
			port = p
		}
		if q := u.Query(); q.Get("auto_tls") == "false" {
			autoTLS = false
		}
	} else {
		host = cfg.Host
		port = cfg.Port
		username, password = cfg.Username, cfg.Password
	}
	if scheme == "" {
		scheme = "smtp"
	}
	if scheme != "smtp" && scheme != "smtps" {
		return "", 0, "", "", "", false, fmt.Errorf("mail: unsupported scheme %q", scheme)
	}
	if host == "" {
		host = "127.0.0.1"
	}
	if port == 0 {
		if scheme == "smtps" {
			port = 465
		} else {
			port = 25
		}
	}
	return host, port, scheme, username, password, autoTLS, nil
}
