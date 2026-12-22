package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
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

func localTarget(vol VolumeConfig, remoteName string) (string, error) {
	base, err := localBasePath(vol)
	if err != nil {
		return "", err
	}
	clean, err := normalizeRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	target := filepath.Join(base, filepath.FromSlash(clean))
	rel, err := filepath.Rel(base, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("storage path escapes volume root")
	}
	return target, nil
}

func checkVolumeType(vol VolumeConfig) error {
	if vol.Type != "" && vol.Type != "local" {
		return fmt.Errorf("volume type %q is not supported yet (only local volumes are implemented so far)", vol.Type)
	}
	return nil
}

// PutFile uploads localPath to the volume under remoteName.
func PutFile(ctx context.Context, vol VolumeConfig, localPath, remoteName string) error {
	if err := checkVolumeType(vol); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := localTarget(vol, remoteName)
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
func GetFile(ctx context.Context, vol VolumeConfig, remoteName, localPath string) error {
	if err := checkVolumeType(vol); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	source, err := localTarget(vol, remoteName)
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
func OpenReader(ctx context.Context, vol VolumeConfig, remoteName string) (io.ReadCloser, error) {
	if err := checkVolumeType(vol); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	source, err := localTarget(vol, remoteName)
	if err != nil {
		return nil, err
	}
	return os.Open(source)
}

// DeleteFile removes remoteName from the volume. Missing files are not an error.
func DeleteFile(ctx context.Context, vol VolumeConfig, remoteName string) error {
	if err := checkVolumeType(vol); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	target, err := localTarget(vol, remoteName)
	if err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("delete stored file: %w", err)
	}
	return nil
}

// TestVolume verifies that the volume can be written to.
func TestVolume(ctx context.Context, vol VolumeConfig) error {
	if err := checkVolumeType(vol); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	base, err := localBasePath(vol)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(base, 0o750); err != nil {
		return fmt.Errorf("create volume directory: %w", err)
	}
	probe, err := os.CreateTemp(base, ".databasement-probe-*")
	if err != nil {
		return fmt.Errorf("volume path is not writable: %w", err)
	}
	name := probe.Name()
	if _, err := probe.WriteString("ok"); err != nil {
		probe.Close()
		os.Remove(name)
		return fmt.Errorf("write probe: %w", err)
	}
	if err := probe.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Remove(name)
}
