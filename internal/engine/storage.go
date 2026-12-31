package engine

import (
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"databasement/internal/model"
)

// Filesystem is the storage backend used to transfer backup archives to and
// from a volume.
type Filesystem interface {
	PutFile(ctx context.Context, localPath, remoteName string) error
	GetFile(ctx context.Context, remoteName, localPath string) error
	OpenReader(ctx context.Context, remoteName string) (io.ReadCloser, error)
	DeleteFile(ctx context.Context, remoteName string) error
	Exists(ctx context.Context, remoteName string) (bool, error)
	TestConnection(ctx context.Context) error
}

// filesystemFor builds the storage backend for a volume configuration.
func filesystemFor(vol VolumeConfig) (Filesystem, error) {
	switch strings.ToLower(strings.TrimSpace(vol.Type)) {
	case "", string(model.VolumeLocal):
		return newLocalFilesystem(vol)
	case string(model.VolumeS3):
		return newS3Filesystem(vol)
	case string(model.VolumeSFTP):
		return newSftpFilesystem(vol)
	case string(model.VolumeFTP):
		return newFtpFilesystem(vol)
	case string(model.VolumeAzure):
		return newAzureFilesystem(vol)
	case string(model.VolumeGDrive):
		return newGDriveFilesystem(vol)
	default:
		return nil, fmt.Errorf("volume type %q is not supported yet", vol.Type)
	}
}

const (
	defaultUploadAttempts = 3
	defaultUploadBackoff  = 500 * time.Millisecond
)

// uploadPolicy controls the retry behaviour of PutFile.
type uploadPolicy struct {
	attempts int
	backoff  time.Duration
}

// uploadPolicyFromEnv reads the upload retry configuration from the
// environment, falling back to three attempts with exponential backoff.
func uploadPolicyFromEnv() uploadPolicy {
	policy := uploadPolicy{attempts: defaultUploadAttempts, backoff: defaultUploadBackoff}
	if raw := strings.TrimSpace(os.Getenv("DATABASEMENT_UPLOAD_ATTEMPTS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n >= 1 {
			policy.attempts = n
		}
	}
	if raw := strings.TrimSpace(os.Getenv("DATABASEMENT_UPLOAD_RETRY_BACKOFF")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d >= 0 {
			policy.backoff = d
		}
	}
	return policy
}

// putFileWithRetry uploads a file, retrying failures with exponential backoff.
// It stops early when the context is cancelled and returns the last error once
// the attempts are exhausted.
func putFileWithRetry(ctx context.Context, fs Filesystem, localPath, remoteName string, policy uploadPolicy) error {
	if policy.attempts < 1 {
		policy.attempts = 1
	}
	var lastErr error
	delay := policy.backoff
	for attempt := 1; attempt <= policy.attempts; attempt++ {
		if err := ctx.Err(); err != nil {
			if lastErr != nil {
				return lastErr
			}
			return err
		}
		err := fs.PutFile(ctx, localPath, remoteName)
		if err == nil {
			return nil
		}
		lastErr = err
		if attempt == policy.attempts {
			break
		}
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return lastErr
			case <-timer.C:
			}
		}
		delay *= 2
	}
	return fmt.Errorf("upload failed after %d attempt(s): %w", policy.attempts, lastErr)
}

// PutFile uploads localPath to the volume under remoteName.
func PutFile(ctx context.Context, vol VolumeConfig, localPath, remoteName string) error {
	fs, err := filesystemFor(vol)
	if err != nil {
		return err
	}
	return putFileWithRetry(ctx, fs, localPath, remoteName, uploadPolicyFromEnv())
}

// GetFile downloads remoteName from the volume into localPath.
func GetFile(ctx context.Context, vol VolumeConfig, remoteName, localPath string) error {
	fs, err := filesystemFor(vol)
	if err != nil {
		return err
	}
	return fs.GetFile(ctx, remoteName, localPath)
}

// OpenReader opens a stored file for streaming (used by snapshot downloads).
func OpenReader(ctx context.Context, vol VolumeConfig, remoteName string) (io.ReadCloser, error) {
	fs, err := filesystemFor(vol)
	if err != nil {
		return nil, err
	}
	return fs.OpenReader(ctx, remoteName)
}

// DeleteFile removes remoteName from the volume. Missing files are not an error.
func DeleteFile(ctx context.Context, vol VolumeConfig, remoteName string) error {
	fs, err := filesystemFor(vol)
	if err != nil {
		return err
	}
	return fs.DeleteFile(ctx, remoteName)
}

// FileExists reports whether remoteName is present on the volume.
func FileExists(ctx context.Context, vol VolumeConfig, remoteName string) (bool, error) {
	fs, err := filesystemFor(vol)
	if err != nil {
		return false, err
	}
	return fs.Exists(ctx, remoteName)
}

// TestVolume verifies that the volume can be written to.
func TestVolume(ctx context.Context, vol VolumeConfig) error {
	fs, err := filesystemFor(vol)
	if err != nil {
		return err
	}
	return fs.TestConnection(ctx)
}
