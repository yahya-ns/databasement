package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"databasement/internal/model"
)

// sftpFilesystem stores archives on an SFTP server.
type sftpFilesystem struct {
	name          string
	host          string
	port          int
	username      string
	password      string
	privateKey    string
	keyPassphrase string
	root          string
	timeout       int
}

func newSftpFilesystem(vol VolumeConfig) (*sftpFilesystem, error) {
	host := strings.TrimSpace(vol.String("host"))
	if host == "" {
		return nil, fmt.Errorf("volume %q: host is required", vol.Name)
	}

	port := 22
	if rawPort, err := vol.StringOrNumber("port"); err != nil {
		return nil, fmt.Errorf("volume %q: invalid port: %w", vol.Name, err)
	} else if rawPort != "" {
		p, err := strconv.Atoi(rawPort)
		if err != nil {
			return nil, fmt.Errorf("volume %q: invalid port %q", vol.Name, rawPort)
		}
		if p < 1 || p > 65535 {
			return nil, fmt.Errorf("volume %q: port must be between 1 and 65535", vol.Name)
		}
		port = p
	}

	username := strings.TrimSpace(vol.String("username"))
	if username == "" {
		return nil, fmt.Errorf("volume %q: username is required", vol.Name)
	}

	password := vol.String("password")
	privateKey := vol.String("private_key")
	keyPassphrase := vol.String("key_passphrase")

	// Require exactly one of password or private_key (not both).
	if password != "" && privateKey != "" {
		return nil, fmt.Errorf("volume %q: either password or private_key must be provided, not both", vol.Name)
	}
	if password == "" && privateKey == "" {
		return nil, fmt.Errorf("volume %q: either password or private_key must be provided", vol.Name)
	}

	root := strings.TrimSpace(vol.String("root"))
	if root == "" {
		root = "/"
	} else {
		if strings.Contains(root, "..") {
			return nil, fmt.Errorf("volume %q: root path contains path traversal sequences (..)", vol.Name)
		}
		if strings.Contains(root, `\`) {
			return nil, fmt.Errorf("volume %q: root path contains backslashes", vol.Name)
		}
		if strings.ContainsRune(root, '\x00') {
			return nil, fmt.Errorf("volume %q: root path contains invalid characters", vol.Name)
		}
		if len(root) > 500 {
			return nil, fmt.Errorf("volume %q: root path may not exceed 500 characters", vol.Name)
		}
		root = path.Clean(root)
	}

	timeout := 10
	if rawTimeout, err := vol.StringOrNumber("timeout"); err != nil {
		return nil, fmt.Errorf("volume %q: invalid timeout: %w", vol.Name, err)
	} else if rawTimeout != "" {
		t, err := strconv.Atoi(rawTimeout)
		if err != nil {
			return nil, fmt.Errorf("volume %q: invalid timeout %q", vol.Name, rawTimeout)
		}
		if t < 1 || t > 300 {
			return nil, fmt.Errorf("volume %q: timeout must be between 1 and 300 seconds", vol.Name)
		}
		timeout = t
	}

	return &sftpFilesystem{
		name:          vol.Name,
		host:          host,
		port:          port,
		username:      username,
		password:      password,
		privateKey:    privateKey,
		keyPassphrase: keyPassphrase,
		root:          root,
		timeout:       timeout,
	}, nil
}

func parseSftpPrivateKey(privateKey, passphrase string) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey([]byte(privateKey))
	if err == nil {
		return signer, nil
	}
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		if passphrase == "" {
			return nil, fmt.Errorf("private key is encrypted but no passphrase was provided")
		}
		signer, err = ssh.ParsePrivateKeyWithPassphrase([]byte(privateKey), []byte(passphrase))
		if err != nil {
			return nil, fmt.Errorf("parse private key: %w", err)
		}
		return signer, nil
	}
	return nil, fmt.Errorf("parse private key: %w", err)
}

// connect dials the SSH server and opens an SFTP session. The caller owns both
// clients and must close them. No connection state is kept on the filesystem.
func (s *sftpFilesystem) connect(ctx context.Context) (*sftp.Client, *ssh.Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	var auths []ssh.AuthMethod
	if s.password != "" {
		auths = append(auths, ssh.Password(s.password))
	} else if s.privateKey != "" {
		signer, err := parseSftpPrivateKey(s.privateKey, s.keyPassphrase)
		if err != nil {
			return nil, nil, err
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	timeout := time.Duration(s.timeout) * time.Second
	config := &ssh.ClientConfig{
		User:            s.username,
		Auth:            auths,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         timeout,
	}
	addr := net.JoinHostPort(s.host, strconv.Itoa(s.port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, nil, fmt.Errorf("ssh dial %s: %w", addr, err)
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("ssh deadline: %w", err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, config)
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("ssh handshake: %w", err)
	}
	// Clear the handshake deadline so long transfers are not cut off.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("ssh deadline: %w", err)
	}
	sshClient := ssh.NewClient(sshConn, chans, reqs)
	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		_ = sshClient.Close()
		return nil, nil, fmt.Errorf("sftp session: %w", err)
	}
	return sftpClient, sshClient, nil
}

func closeSftpClients(sftpClient *sftp.Client, sshClient *ssh.Client) {
	if sftpClient != nil {
		_ = sftpClient.Close()
	}
	if sshClient != nil {
		_ = sshClient.Close()
	}
}

func (s *sftpFilesystem) target(remoteName string) (string, error) {
	clean, err := normalizeRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	joined := path.Join(s.root, clean)
	base := strings.TrimSuffix(s.root, "/")
	if base != "" && joined != base && !strings.HasPrefix(joined, base+"/") {
		return "", fmt.Errorf("storage path escapes volume root")
	}
	if base == "" && !strings.HasPrefix(joined, "/") {
		return "", fmt.Errorf("storage path escapes volume root")
	}
	return joined, nil
}

// PutFile uploads localPath to the SFTP server under remoteName using an atomic
// .part file that is removed if any step fails.
func (s *sftpFilesystem) PutFile(ctx context.Context, localPath, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := s.target(remoteName)
	if err != nil {
		return err
	}

	sftpClient, sshClient, err := s.connect(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer closeSftpClients(sftpClient, sshClient)

	if err := sftpClient.MkdirAll(path.Dir(target)); err != nil {
		return fmt.Errorf("create remote directory: %w", err)
	}

	in, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer in.Close()

	tmp := target + ".part"
	out, err := sftpClient.Create(tmp)
	if err != nil {
		return fmt.Errorf("create remote file: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = sftpClient.Remove(tmp)
		return fmt.Errorf("write remote file: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = sftpClient.Remove(tmp)
		return fmt.Errorf("close remote file: %w", err)
	}
	if err := sftpClient.PosixRename(tmp, target); err != nil {
		if renameErr := sftpClient.Rename(tmp, target); renameErr != nil {
			_ = sftpClient.Remove(target)
			if retryErr := sftpClient.Rename(tmp, target); retryErr != nil {
				_ = sftpClient.Remove(tmp)
				return fmt.Errorf("finalize remote file: %w", retryErr)
			}
		}
	}
	return nil
}

// GetFile downloads remoteName from the SFTP server into localPath.
func (s *sftpFilesystem) GetFile(ctx context.Context, remoteName, localPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := s.target(remoteName)
	if err != nil {
		return err
	}

	sftpClient, sshClient, err := s.connect(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer closeSftpClients(sftpClient, sshClient)

	in, err := sftpClient.Open(source)
	if err != nil {
		return fmt.Errorf("open remote file: %w", err)
	}
	defer in.Close()

	out, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("create local file: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(localPath)
		return fmt.Errorf("copy remote file: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(localPath)
		return fmt.Errorf("close local file: %w", err)
	}
	return nil
}

// OpenReader opens a stored file for streaming (used by snapshot downloads).
func (s *sftpFilesystem) OpenReader(ctx context.Context, remoteName string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := s.target(remoteName)
	if err != nil {
		return nil, err
	}

	sftpClient, sshClient, err := s.connect(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	in, err := sftpClient.Open(source)
	if err != nil {
		closeSftpClients(sftpClient, sshClient)
		return nil, fmt.Errorf("open remote file: %w", err)
	}
	return &sftpReadCloser{
		reader:     in,
		sftpClient: sftpClient,
		sshClient:  sshClient,
	}, nil
}

// sftpReadCloser wraps a sftp.File to close the file and both SSH clients.
type sftpReadCloser struct {
	reader     *sftp.File
	sftpClient *sftp.Client
	sshClient  *ssh.Client
}

func (r *sftpReadCloser) Read(p []byte) (n int, err error) {
	return r.reader.Read(p)
}

func (r *sftpReadCloser) Close() error {
	var firstErr error
	if err := r.reader.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := r.sftpClient.Close(); err != nil && firstErr == nil {
		firstErr = err
	}
	if r.sshClient != nil {
		if err := r.sshClient.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// DeleteFile removes remoteName from the SFTP server. Missing files are ignored.
func (s *sftpFilesystem) DeleteFile(ctx context.Context, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := s.target(remoteName)
	if err != nil {
		return err
	}

	sftpClient, sshClient, err := s.connect(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer closeSftpClients(sftpClient, sshClient)

	if err := sftpClient.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("delete remote file: %w", err)
	}
	return nil
}

// Exists reports whether remoteName is present on the SFTP server.
func (s *sftpFilesystem) Exists(ctx context.Context, remoteName string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	target, err := s.target(remoteName)
	if err != nil {
		return false, err
	}

	sftpClient, sshClient, err := s.connect(ctx)
	if err != nil {
		return false, fmt.Errorf("connect: %w", err)
	}
	defer closeSftpClients(sftpClient, sshClient)

	info, err := sftpClient.Stat(target)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("stat remote file: %w", err)
	}
	return !info.IsDir(), nil
}

// TestConnection writes a probe file, reads it back and deletes it.
func (s *sftpFilesystem) TestConnection(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	probe, err := os.CreateTemp("", "databasement-probe-*")
	if err != nil {
		return fmt.Errorf("create probe file: %w", err)
	}
	probePath := probe.Name()
	defer os.Remove(probePath)
	if _, err := probe.WriteString("ok"); err != nil {
		probe.Close()
		return fmt.Errorf("write probe: %w", err)
	}
	if err := probe.Close(); err != nil {
		return err
	}

	remoteName := ".databasement-probe-" + model.NewID()
	if err := s.PutFile(ctx, probePath, remoteName); err != nil {
		return fmt.Errorf("write probe: %w", err)
	}
	deleted := false
	defer func() {
		if !deleted {
			_ = s.DeleteFile(context.Background(), remoteName)
		}
	}()

	reader, err := s.OpenReader(ctx, remoteName)
	if err != nil {
		return fmt.Errorf("read probe: %w", err)
	}
	content, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil {
		return fmt.Errorf("read probe: %w", readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("read probe: %w", closeErr)
	}
	if string(content) != "ok" {
		return fmt.Errorf("read probe: unexpected content %q", string(content))
	}
	deleted = true
	if err := s.DeleteFile(ctx, remoteName); err != nil {
		return fmt.Errorf("delete probe: %w", err)
	}
	return nil
}
