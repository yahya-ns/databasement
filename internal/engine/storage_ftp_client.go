package engine

import (
	"bufio"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

type ftpConn struct {
	conn    net.Conn
	r       *bufio.Reader
	w       *bufio.Writer
	host    string
	ssl     bool
	passive bool
	timeout time.Duration
}

func (f *ftpFilesystem) dial(ctx context.Context) (*ftpConn, error) {
	timeout := time.Duration(f.timeout) * time.Second
	addr := net.JoinHostPort(f.host, strconv.Itoa(f.port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("ftp dial %s: %w", addr, err)
	}
	c := &ftpConn{conn: conn, r: bufio.NewReader(conn), w: bufio.NewWriter(conn), host: f.host,
		ssl: f.ssl, passive: f.passive, timeout: timeout}
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := c.expect(220, ""); err != nil {
		c.close()
		return nil, fmt.Errorf("ftp greeting: %w", err)
	}
	if f.ssl {
		if err := c.startTLS(); err != nil {
			c.close()
			return nil, err
		}
	}
	if code, msg, err := c.cmd("USER %s", f.username); err != nil {
		c.close()
		return nil, fmt.Errorf("ftp user: %w", err)
	} else if code != 331 && code != 230 {
		c.close()
		return nil, fmt.Errorf("ftp user rejected: %d %s", code, msg)
	}
	if code, msg, err := c.cmd("PASS %s", f.password); err != nil {
		c.close()
		return nil, fmt.Errorf("ftp pass: %w", err)
	} else if code != 230 && code != 202 {
		c.close()
		return nil, fmt.Errorf("ftp login failed: %d %s", code, msg)
	}
	if err := c.expect(200, "TYPE I"); err != nil {
		c.close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return c, nil
}

func (c *ftpConn) startTLS() error {
	code, msg, err := c.cmd("AUTH TLS")
	if err != nil {
		return fmt.Errorf("ftp AUTH TLS: %w", err)
	}
	if code != 234 {
		return fmt.Errorf("ftp server refused TLS: %d %s", code, msg)
	}
	tlsConn := tls.Client(c.conn, &tls.Config{ServerName: c.host, InsecureSkipVerify: true}) //nolint:gosec // self-hosted FTP servers commonly use self-signed certificates
	if err := tlsConn.Handshake(); err != nil {
		return fmt.Errorf("ftp TLS handshake: %w", err)
	}
	c.conn = tlsConn
	c.r = bufio.NewReader(tlsConn)
	c.w = bufio.NewWriter(tlsConn)
	for _, command := range []string{"PBSZ 0", "PROT P"} {
		if err := c.expect(200, command); err != nil {
			return err
		}
	}
	return nil
}

func (c *ftpConn) readReply() (int, string, error) {
	line, err := c.r.ReadString('\n')
	if err != nil {
		return 0, "", err
	}
	line = strings.TrimRight(line, "\r\n")
	if len(line) < 3 {
		return 0, "", fmt.Errorf("malformed FTP reply %q", line)
	}
	code, err := strconv.Atoi(line[:3])
	if err != nil {
		return 0, "", fmt.Errorf("malformed FTP reply %q", line)
	}
	msg := ""
	if len(line) > 4 {
		msg = line[4:]
	}
	if len(line) >= 4 && line[3] == '-' {
		for {
			next, err := c.r.ReadString('\n')
			if err != nil {
				return 0, "", err
			}
			next = strings.TrimRight(next, "\r\n")
			if len(next) > 4 && next[:3] == line[:3] && next[3] == ' ' {
				msg += "\n" + next[4:]
				break
			}
		}
	}
	return code, msg, nil
}

func (c *ftpConn) cmd(format string, args ...any) (int, string, error) {
	line := fmt.Sprintf(format, args...)
	if _, err := c.w.WriteString(line + "\r\n"); err != nil {
		return 0, "", err
	}
	if err := c.w.Flush(); err != nil {
		return 0, "", err
	}
	return c.readReply()
}

func (c *ftpConn) expect(want int, command string) error {
	var code int
	var msg string
	var err error
	if command == "" {
		code, msg, err = c.readReply()
	} else {
		code, msg, err = c.cmd("%s", command)
	}
	if err != nil {
		return fmt.Errorf("ftp %s: %w", command, err)
	}
	if code != want {
		return fmt.Errorf("ftp %s failed: %d %s", command, code, msg)
	}
	return nil
}

func (c *ftpConn) close() {
	_ = c.w.Flush()
	_ = c.conn.Close()
}

type ftpData struct {
	conn     net.Conn
	listener net.Listener
	host     string
	ssl      bool
	timeout  time.Duration
}

// prepareData sets up the data channel before the transfer command is issued.
// Passive connections dial immediately; active mode lets the server connect
// once it receives RETR/STOR.
func (c *ftpConn) prepareData() (*ftpData, error) {
	d := &ftpData{host: c.host, ssl: c.ssl, timeout: c.timeout}
	if c.passive {
		port, err := c.openPassive()
		if err != nil {
			return nil, err
		}
		host := c.host
		if addr, ok := c.conn.RemoteAddr().(*net.TCPAddr); ok {
			host = addr.IP.String()
		}
		raw, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), c.timeout)
		if err != nil {
			return nil, fmt.Errorf("ftp data connection: %w", err)
		}
		d.conn = raw
		return d, nil
	}
	ln, err := c.openActive()
	if err != nil {
		return nil, err
	}
	d.listener = ln
	return d, nil
}

func (d *ftpData) acquire() (net.Conn, error) {
	raw := d.conn
	if raw == nil {
		conn, err := d.listener.Accept()
		_ = d.listener.Close()
		if err != nil {
			return nil, fmt.Errorf("ftp active accept: %w", err)
		}
		raw = conn
	}
	if d.ssl {
		tlsConn := tls.Client(raw, &tls.Config{ServerName: d.host, InsecureSkipVerify: true}) //nolint:gosec // same self-signed handling as the control channel
		if err := tlsConn.Handshake(); err != nil {
			_ = raw.Close()
			return nil, fmt.Errorf("ftp data TLS handshake: %w", err)
		}
		return tlsConn, nil
	}
	return raw, nil
}

func (d *ftpData) close() {
	if d.conn != nil {
		_ = d.conn.Close()
	}
	if d.listener != nil {
		_ = d.listener.Close()
	}
}

func (c *ftpConn) openPassive() (int, error) {
	if code, msg, err := c.cmd("EPSV"); err == nil && code == 229 {
		start := strings.Index(msg, "|||")
		if start >= 0 {
			rest := msg[start+3:]
			if end := strings.Index(rest, "|"); end > 0 {
				if port, err := strconv.Atoi(rest[:end]); err == nil && port > 0 && port <= 65535 {
					return port, nil
				}
			}
		}
	}
	code, msg, err := c.cmd("PASV")
	if err != nil {
		return 0, fmt.Errorf("ftp PASV: %w", err)
	}
	if code != 227 {
		return 0, fmt.Errorf("ftp PASV failed: %d %s", code, msg)
	}
	start := strings.Index(msg, "(")
	end := strings.Index(msg, ")")
	if start < 0 || end <= start {
		return 0, fmt.Errorf("ftp PASV: invalid reply %q", msg)
	}
	parts := strings.Split(msg[start+1:end], ",")
	if len(parts) != 6 {
		return 0, fmt.Errorf("ftp PASV: invalid reply %q", msg)
	}
	p1, err1 := strconv.Atoi(strings.TrimSpace(parts[4]))
	p2, err2 := strconv.Atoi(strings.TrimSpace(parts[5]))
	if err1 != nil || err2 != nil {
		return 0, fmt.Errorf("ftp PASV: invalid port in %q", msg)
	}
	return p1*256 + p2, nil
}

func (c *ftpConn) openActive() (net.Listener, error) {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("ftp active listener: %w", err)
	}
	local := ln.Addr().(*net.TCPAddr)
	ip := local.IP.To4()
	if ip == nil {
		_ = ln.Close()
		return nil, fmt.Errorf("ftp active mode requires an IPv4 address")
	}
	p := local.Port
	command := fmt.Sprintf("PORT %d,%d,%d,%d,%d,%d", ip[0], ip[1], ip[2], ip[3], p/256, p%256)
	if code, msg, err := c.cmd("%s", command); err != nil {
		_ = ln.Close()
		return nil, fmt.Errorf("ftp PORT: %w", err)
	} else if code != 200 {
		_ = ln.Close()
		return nil, fmt.Errorf("ftp PORT failed: %d %s", code, msg)
	}
	if tcp, ok := ln.(*net.TCPListener); ok {
		_ = tcp.SetDeadline(time.Now().Add(c.timeout))
	}
	return ln, nil
}
