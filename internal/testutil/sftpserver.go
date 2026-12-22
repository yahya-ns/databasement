// Package testutil provides in-process fakes shared by the tests.
package testutil

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/subtle"
	"encoding/pem"
	"fmt"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// SFTPPathForLocal returns the SFTP path that resolves to localPath on the
// pkg/sftp test server, which maps absolute SFTP paths onto the local
// filesystem (including the "/C:/..." drive form on Windows).
func SFTPPathForLocal(localPath string) string {
	slash := filepath.ToSlash(localPath)
	if strings.HasPrefix(slash, "/") {
		return slash
	}
	return "/" + slash
}

// NewSSHKey generates an ed25519 key pair and returns its signer, public key
// and PEM-encoded private key. The private key is encrypted when passphrase is
// non-empty.
func NewSSHKey(t *testing.T, passphrase string) (ssh.Signer, ssh.PublicKey, string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("new signer: %v", err)
	}
	sshPub, err := ssh.NewPublicKey(pub)
	if err != nil {
		t.Fatalf("new public key: %v", err)
	}
	var block *pem.Block
	if passphrase != "" {
		block, err = ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(passphrase))
	} else {
		block, err = ssh.MarshalPrivateKey(priv, "")
	}
	if err != nil {
		t.Fatalf("marshal private key: %v", err)
	}
	return signer, sshPub, string(pem.EncodeToMemory(block))
}

// SFTPServer is a minimal in-process SSH server that serves the sftp subsystem.
type SFTPServer struct {
	Host     string
	Port     int
	Root     string
	Username string
	Password string

	config   *ssh.ServerConfig
	listener net.Listener
	mu       sync.Mutex
	conns    []net.Conn
}

// StartSFTPServer starts an SSH/SFTP server on 127.0.0.1:0 rooted at rootDir.
// It accepts the configured username/password and the given public keys. The
// server is closed when the test finishes.
func StartSFTPServer(t *testing.T, rootDir, username, password string, authorizedKeys ...ssh.PublicKey) *SFTPServer {
	t.Helper()
	_, _, hostKey := NewSSHKey(t, "")
	hostSigner, err := ssh.ParsePrivateKey([]byte(hostKey))
	if err != nil {
		t.Fatalf("parse host key: %v", err)
	}
	s := &SFTPServer{Root: rootDir, Username: username, Password: password}
	config := &ssh.ServerConfig{
		PasswordCallback: func(c ssh.ConnMetadata, pw []byte) (*ssh.Permissions, error) {
			if c.User() == username && password != "" &&
				subtle.ConstantTimeCompare(pw, []byte(password)) == 1 {
				return &ssh.Permissions{}, nil
			}
			return nil, fmt.Errorf("password auth failed for %q", c.User())
		},
		PublicKeyCallback: func(c ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if c.User() != username {
				return nil, fmt.Errorf("unknown user %q", c.User())
			}
			for _, allowed := range authorizedKeys {
				if bytes.Equal(allowed.Marshal(), key.Marshal()) {
					return &ssh.Permissions{}, nil
				}
			}
			return nil, fmt.Errorf("public key not authorized")
		},
	}
	config.AddHostKey(hostSigner)
	s.config = config

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	s.listener = listener
	host, portStr, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatalf("split host port: %v", err)
	}
	s.Host = host
	if _, err := fmt.Sscanf(portStr, "%d", &s.Port); err != nil {
		t.Fatalf("parse port: %v", err)
	}
	t.Cleanup(func() {
		_ = listener.Close()
		s.mu.Lock()
		for _, conn := range s.conns {
			_ = conn.Close()
		}
		s.mu.Unlock()
	})

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			go s.handleConn(conn)
		}
	}()
	return s
}

func (s *SFTPServer) handleConn(conn net.Conn) {
	defer conn.Close()
	sshConn, chans, reqs, err := ssh.NewServerConn(conn, s.config)
	if err != nil {
		return
	}
	defer sshConn.Close()
	go ssh.DiscardRequests(reqs)
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, chReqs, err := newChannel.Accept()
		if err != nil {
			continue
		}
		go s.handleSession(ch, chReqs)
	}
}

func (s *SFTPServer) handleSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		if req.Type != "subsystem" {
			_ = req.Reply(false, nil)
			continue
		}
		var payload struct{ Name string }
		if err := ssh.Unmarshal(req.Payload, &payload); err != nil || payload.Name != "sftp" {
			_ = req.Reply(false, nil)
			continue
		}
		if err := req.Reply(true, nil); err != nil {
			return
		}
		server, err := sftp.NewServer(ch, sftp.WithServerWorkingDirectory(SFTPPathForLocal(s.Root)))
		if err != nil {
			return
		}
		_ = server.Serve()
		return
	}
}
