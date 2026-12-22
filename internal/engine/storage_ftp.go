package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strconv"
	"strings"

	"databasement/internal/model"
)

// ftpFilesystem stores archives on an FTP (or explicit FTPS) server.
type ftpFilesystem struct {
	name     string
	host     string
	port     int
	username string
	password string
	root     string
	ssl      bool
	passive  bool
	timeout  int
}

func newFtpFilesystem(vol VolumeConfig) (*ftpFilesystem, error) {
	host := strings.TrimSpace(vol.String("host"))
	if host == "" {
		return nil, fmt.Errorf("volume %q: host is required", vol.Name)
	}
	port := 21
	if raw, err := vol.StringOrNumber("port"); err != nil {
		return nil, fmt.Errorf("volume %q: invalid port: %w", vol.Name, err)
	} else if raw != "" {
		p, err := strconv.Atoi(raw)
		if err != nil || p < 1 || p > 65535 {
			return nil, fmt.Errorf("volume %q: port must be between 1 and 65535", vol.Name)
		}
		port = p
	}
	username := strings.TrimSpace(vol.String("username"))
	if username == "" {
		return nil, fmt.Errorf("volume %q: username is required", vol.Name)
	}
	password := vol.String("password")
	if password == "" {
		return nil, fmt.Errorf("volume %q: password is required", vol.Name)
	}
	root := strings.TrimSpace(vol.String("root"))
	if root == "" {
		root = "/"
	} else {
		if strings.Contains(root, "..") || strings.Contains(root, `\`) || strings.ContainsRune(root, '\x00') {
			return nil, fmt.Errorf("volume %q: root path contains invalid characters", vol.Name)
		}
		if len(root) > 500 {
			return nil, fmt.Errorf("volume %q: root path may not exceed 500 characters", vol.Name)
		}
		root = path.Clean(root)
	}
	timeout := 90
	if raw, err := vol.StringOrNumber("timeout"); err != nil {
		return nil, fmt.Errorf("volume %q: invalid timeout: %w", vol.Name, err)
	} else if raw != "" {
		t, err := strconv.Atoi(raw)
		if err != nil || t < 1 || t > 300 {
			return nil, fmt.Errorf("volume %q: timeout must be between 1 and 300 seconds", vol.Name)
		}
		timeout = t
	}
	return &ftpFilesystem{
		name: vol.Name, host: host, port: port, username: username, password: password,
		root: root, ssl: volBool(vol, "ssl", false), passive: volBool(vol, "passive", true), timeout: timeout,
	}, nil
}

func volBool(vol VolumeConfig, key string, fallback bool) bool {
	raw, ok := vol.Config[key]
	if !ok || raw == nil {
		return fallback
	}
	switch value := raw.(type) {
	case bool:
		return value
	case string:
		if parsed, err := strconv.ParseBool(strings.TrimSpace(value)); err == nil {
			return parsed
		}
	}
	return fallback
}

func (f *ftpFilesystem) target(remoteName string) (string, error) {
	clean, err := normalizeRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	joined := path.Join(f.root, clean)
	base := strings.TrimSuffix(f.root, "/")
	if base != "" && joined != base && !strings.HasPrefix(joined, base+"/") {
		return "", fmt.Errorf("storage path escapes volume root")
	}
	if base == "" && !strings.HasPrefix(joined, "/") {
		return "", fmt.Errorf("storage path escapes volume root")
	}
	return joined, nil
}

// PutFile uploads localPath under remoteName via a .part file that is removed on failure.
func (f *ftpFilesystem) PutFile(ctx context.Context, localPath, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := f.target(remoteName)
	if err != nil {
		return err
	}
	conn, err := f.dial(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.close()
	if err := conn.mkdirAll(path.Dir(target)); err != nil {
		return fmt.Errorf("create remote directory: %w", err)
	}
	in, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer in.Close()
	tmp := target + ".part"
	if err := conn.stor(tmp, in); err != nil {
		_ = conn.dele(tmp)
		return fmt.Errorf("write remote file: %w", err)
	}
	if err := conn.rename(tmp, target); err != nil {
		_ = conn.dele(target)
		if retryErr := conn.rename(tmp, target); retryErr != nil {
			_ = conn.dele(tmp)
			return fmt.Errorf("finalize remote file: %w", retryErr)
		}
	}
	return nil
}

func (f *ftpFilesystem) GetFile(ctx context.Context, remoteName, localPath string) error {
	reader, err := f.OpenReader(ctx, remoteName)
	if err != nil {
		return err
	}
	out, err := os.Create(localPath)
	if err != nil {
		reader.Close()
		return fmt.Errorf("create local file: %w", err)
	}
	_, copyErr := io.Copy(out, reader)
	closeOut := out.Close()
	closeIn := reader.Close()
	if copyErr != nil {
		_ = os.Remove(localPath)
		return fmt.Errorf("copy remote file: %w", copyErr)
	}
	if closeOut != nil {
		_ = os.Remove(localPath)
		return fmt.Errorf("close local file: %w", closeOut)
	}
	if closeIn != nil {
		return fmt.Errorf("close remote file: %w", closeIn)
	}
	return nil
}

func (f *ftpFilesystem) OpenReader(ctx context.Context, remoteName string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	target, err := f.target(remoteName)
	if err != nil {
		return nil, err
	}
	conn, err := f.dial(ctx)
	if err != nil {
		return nil, fmt.Errorf("connect: %w", err)
	}
	data, err := conn.openRetr(target)
	if err != nil {
		conn.close()
		return nil, fmt.Errorf("open remote file: %w", err)
	}
	return &ftpReadCloser{data: data, conn: conn}, nil
}

func (f *ftpFilesystem) DeleteFile(ctx context.Context, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := f.target(remoteName)
	if err != nil {
		return err
	}
	conn, err := f.dial(ctx)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.close()
	if err := conn.dele(target); err != nil {
		return fmt.Errorf("delete remote file: %w", err)
	}
	return nil
}

func (f *ftpFilesystem) Exists(ctx context.Context, remoteName string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	target, err := f.target(remoteName)
	if err != nil {
		return false, err
	}
	conn, err := f.dial(ctx)
	if err != nil {
		return false, fmt.Errorf("connect: %w", err)
	}
	defer conn.close()
	code, _, err := conn.cmd("SIZE %s", target)
	if err != nil {
		return false, fmt.Errorf("stat remote file: %w", err)
	}
	if code == 213 {
		return true, nil
	}
	if code == 550 {
		return false, nil
	}
	return false, fmt.Errorf("stat remote file: unexpected FTP reply %d", code)
}

func (f *ftpFilesystem) TestConnection(ctx context.Context) error {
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
	if err := f.PutFile(ctx, probePath, remoteName); err != nil {
		return fmt.Errorf("write probe: %w", err)
	}
	deleted := false
	defer func() {
		if !deleted {
			_ = f.DeleteFile(context.Background(), remoteName)
		}
	}()
	reader, err := f.OpenReader(ctx, remoteName)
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
	if err := f.DeleteFile(ctx, remoteName); err != nil {
		return fmt.Errorf("delete probe: %w", err)
	}
	return nil
}
