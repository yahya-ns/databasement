package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"databasement/internal/model"
)

// normalizeRemoteName validates a slash-separated storage object name.
func normalizeRemoteName(name string) (string, error) {
	name = strings.ReplaceAll(name, "\\", "/")
	cleaned := path.Clean(name)
	if cleaned == "." || cleaned == "" {
		return "", fmt.Errorf("invalid storage file name")
	}
	if strings.HasPrefix(cleaned, "../") || cleaned == ".." || strings.HasPrefix(cleaned, "/") {
		return "", fmt.Errorf("invalid storage file name: %s", name)
	}
	return cleaned, nil
}

func localBasePath(vol VolumeConfig) (string, error) {
	base := strings.TrimSpace(vol.String("path"))
	if base == "" {
		return "", fmt.Errorf("volume %q has no local path configured", vol.Name)
	}
	abs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	return abs, nil
}

// localFilesystem stores archives on a local directory.
type localFilesystem struct {
	name string
	base string
}

func newLocalFilesystem(vol VolumeConfig) (*localFilesystem, error) {
	base, err := localBasePath(vol)
	if err != nil {
		return nil, err
	}
	return &localFilesystem{name: vol.Name, base: base}, nil
}

func (l *localFilesystem) target(remoteName string) (string, error) {
	clean, err := normalizeRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	target := filepath.Join(l.base, filepath.FromSlash(clean))
	rel, err := filepath.Rel(l.base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("storage path escapes volume root")
	}
	return target, nil
}

// PutFile copies localPath into the volume under remoteName using an atomic
// .part file that is removed if any step fails.
func (l *localFilesystem) PutFile(ctx context.Context, localPath, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := l.target(remoteName)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		return fmt.Errorf("create volume directory: %w", err)
	}
	in, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer in.Close()
	tmp := target + ".part"
	out, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("create destination file: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("write destination file: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("finalize destination file: %w", err)
	}
	return nil
}

// GetFile downloads remoteName from the volume into localPath.
func (l *localFilesystem) GetFile(ctx context.Context, remoteName, localPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := l.target(remoteName)
	if err != nil {
		return err
	}
	in, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open stored file: %w", err)
	}
	defer in.Close()
	out, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("create local file: %w", err)
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		return fmt.Errorf("copy stored file: %w", err)
	}
	return out.Close()
}

// OpenReader opens a stored file for streaming (used by snapshot downloads).
func (l *localFilesystem) OpenReader(ctx context.Context, remoteName string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := l.target(remoteName)
	if err != nil {
		return nil, err
	}
	return os.Open(source)
}

// DeleteFile removes remoteName from the volume. Missing files are not an error.
func (l *localFilesystem) DeleteFile(ctx context.Context, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := l.target(remoteName)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete stored file: %w", err)
	}
	return nil
}

// Exists reports whether remoteName is present in the volume directory.
func (l *localFilesystem) Exists(ctx context.Context, remoteName string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	target, err := l.target(remoteName)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(target)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("stat stored file: %w", err)
	}
	return !info.IsDir(), nil
}

// TestConnection writes a probe file, reads it back and deletes it.
func (l *localFilesystem) TestConnection(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.MkdirAll(l.base, 0o750); err != nil {
		return fmt.Errorf("create volume directory: %w", err)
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
	if err := l.PutFile(ctx, probePath, remoteName); err != nil {
		return fmt.Errorf("volume path is not writable: %w", err)
	}
	defer func() { _ = l.DeleteFile(context.Background(), remoteName) }()
	reader, err := l.OpenReader(ctx, remoteName)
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
	return l.DeleteFile(ctx, remoteName)
}
