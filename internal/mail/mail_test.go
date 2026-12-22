package mail

import (
	"bufio"
	"context"
	"net"
	"strings"
	"testing"
	"time"
)

func TestSendOverSMTP(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	captured := make(chan string, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = conn.Write([]byte(s)) }
		write("220 localhost ESMTP\r\n")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					write("250 OK\r\n")
					captured <- data.String()
					continue
				}
				data.WriteString(line)
				continue
			}
			upper := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(upper, "EHLO"):
				write("250-localhost\r\n250 OK\r\n")
			case strings.HasPrefix(upper, "HELO"):
				write("250 localhost\r\n")
			case strings.HasPrefix(upper, "MAIL FROM"):
				write("250 OK\r\n")
			case strings.HasPrefix(upper, "RCPT TO"):
				write("250 OK\r\n")
			case upper == "DATA":
				write("354 go ahead\r\n")
				inData = true
			case upper == "QUIT":
				write("221 bye\r\n")
				return
			default:
				write("250 OK\r\n")
			}
		}
	}()

	port := ln.Addr().(*net.TCPAddr).Port
	cfg := Config{
		Host:        "127.0.0.1",
		Port:        port,
		Scheme:      "smtp",
		FromAddress: "alerts@example.com",
		FromName:    "Databasement",
		Timeout:     3 * time.Second,
	}
	err = Send(context.Background(), cfg, Message{
		To:      []string{"ops@example.com", "dba@example.com"},
		Subject: "Backup Failed: SQLite",
		HTML:    "<h1>Backup Failed</h1><p>boom</p>",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	select {
	case raw := <-captured:
		for _, want := range []string{
			`From: "Databasement" <alerts@example.com>`,
			"To: ops@example.com, dba@example.com",
			"Subject: Backup Failed: SQLite",
			"Content-Type: text/html; charset=UTF-8",
			"<h1>Backup Failed</h1>",
		} {
			if !strings.Contains(raw, want) {
				t.Fatalf("message missing %q:\n%s", want, raw)
			}
		}
	case <-time.After(3 * time.Second):
		t.Fatal("SMTP server did not capture message")
	}
}

func TestSendRequiresFromAddress(t *testing.T) {
	err := Send(context.Background(), Config{Host: "127.0.0.1", Port: 1}, Message{
		To: []string{"ops@example.com"}, Subject: "x", HTML: "x",
	})
	if err == nil || !strings.Contains(err.Error(), "FROM_ADDRESS") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestMailURLOverridesHostAndScheme(t *testing.T) {
	host, port, scheme, user, pass, autoTLS, err := resolve(Config{
		URL:  "smtps://u%40x:p%3Aw@smtp.example.com:465?auto_tls=false",
		Host: "ignored", Port: 1234, Username: "ignored", Password: "ignored", Scheme: "smtp",
	})
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if host != "smtp.example.com" || port != 465 || scheme != "smtps" || user != "u@x" || pass != "p:w" || autoTLS {
		t.Fatalf("unexpected resolve: host=%q port=%d scheme=%q user=%q pass=%q autoTLS=%v", host, port, scheme, user, pass, autoTLS)
	}
	_, port, _, _, _, _, err = resolve(Config{URL: "smtp://smtp.example.com"})
	if err != nil || port != 25 {
		t.Fatalf("default smtp port: port=%d err=%v", port, err)
	}
}
