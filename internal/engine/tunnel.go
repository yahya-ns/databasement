package engine

import (
	"context"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"
)

// Tunnel forwards local TCP connections to a remote address through SSH.
type Tunnel struct {
	Host     string
	Port     int
	listener net.Listener
	client   *ssh.Client
}

// Close stops the listener and closes the SSH connection.
func (t *Tunnel) Close() {
	if t == nil {
		return
	}
	if t.listener != nil {
		_ = t.listener.Close()
	}
	if t.client != nil {
		_ = t.client.Close()
	}
}

func openTunnel(ctx context.Context, cfg SSHConfig, remoteHost string, remotePort int, log Logger) (*Tunnel, error) {
	log = loggerOrNop(log)
	port := cfg.Port
	if port <= 0 {
		port = 22
	}
	auths := make([]ssh.AuthMethod, 0, 2)
	if cfg.Password != "" {
		auths = append(auths, ssh.Password(cfg.Password))
	}
	if cfg.PrivateKey != "" {
		signer, err := ssh.ParsePrivateKey([]byte(cfg.PrivateKey))
		if err != nil {
			return nil, fmt.Errorf("parse SSH private key: %w", err)
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	if len(auths) == 0 {
		return nil, fmt.Errorf("no SSH password or private key configured")
	}
	clientCfg := &ssh.ClientConfig{
		User:            cfg.Username,
		Auth:            auths,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         15 * time.Second,
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: 15 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to SSH server %s: %w", addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, clientCfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("SSH handshake: %w", err)
	}
	client := ssh.NewClient(c, chans, reqs)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	localPort := listener.Addr().(*net.TCPAddr).Port
	remote := net.JoinHostPort(remoteHost, strconv.Itoa(remotePort))
	tunnel := &Tunnel{Port: localPort, listener: listener, client: client}
	if log != nil {
		logf(log, "info", "SSH tunnel opened: 127.0.0.1:%d -> %s via %s@%s", localPort, remote, cfg.Username, addr)
	}

	go func() {
		for {
			local, err := listener.Accept()
			if err != nil {
				return
			}
			go func(local net.Conn) {
				remoteConn, err := client.Dial("tcp", remote)
				if err != nil {
					_ = local.Close()
					return
				}
				go func() {
					_, _ = io.Copy(remoteConn, local)
					_ = remoteConn.Close()
				}()
				_, _ = io.Copy(local, remoteConn)
				_ = local.Close()
			}(local)
		}
	}()
	return tunnel, nil
}
