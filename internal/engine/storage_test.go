package engine

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestNormalizeAndLocalTargetRejectTraversal(t *testing.T) {
	base := t.TempDir()
	fs, err := newLocalFilesystem(VolumeConfig{Name: "local", Type: "local", Config: map[string]any{"path": base}})
	if err != nil {
		t.Fatalf("newLocalFilesystem: %v", err)
	}
	for _, name := range []string{"../escape.txt", "..\\escape.txt", "/etc/passwd", "", "."} {
		if _, err := fs.target(name); err == nil {
			t.Fatalf("target(%q) should be rejected", name)
		}
	}
	if _, err := fs.target("sub/dir/file.txt"); err != nil {
		t.Fatalf("safe name rejected: %v", err)
	}

	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(context.Background(), src, "../escape.txt"); err == nil {
		t.Fatal("PutFile should reject path traversal")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(base), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("file escaped volume root: %v", err)
	}
}

func TestLocalFilesystemPutFileCleansPartialFile(t *testing.T) {
	base := t.TempDir()
	fs, err := newLocalFilesystem(VolumeConfig{Name: "local", Type: "local", Config: map[string]any{"path": base}})
	if err != nil {
		t.Fatalf("newLocalFilesystem: %v", err)
	}
	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	// A directory at the destination makes the final rename fail.
	if err := os.MkdirAll(filepath.Join(base, "blocked"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(context.Background(), src, "blocked"); err == nil {
		t.Fatal("PutFile should fail when destination is a directory")
	}
	if _, err := os.Stat(filepath.Join(base, "blocked.part")); !os.IsNotExist(err) {
		t.Fatalf("partial file was not removed: %v", err)
	}
}

func TestLocalFilesystemExists(t *testing.T) {
	base := t.TempDir()
	fs, err := newLocalFilesystem(VolumeConfig{Name: "local", Type: "local", Config: map[string]any{"path": base}})
	if err != nil {
		t.Fatalf("newLocalFilesystem: %v", err)
	}
	ctx := context.Background()
	if exists, err := fs.Exists(ctx, "missing.txt"); err != nil || exists {
		t.Fatalf("missing file: exists=%v err=%v", exists, err)
	}
	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "nested/present.txt"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	if exists, err := fs.Exists(ctx, "nested/present.txt"); err != nil || !exists {
		t.Fatalf("present file: exists=%v err=%v", exists, err)
	}
	// A directory at the path is not a stored file.
	if err := os.MkdirAll(filepath.Join(base, "folder"), 0o750); err != nil {
		t.Fatal(err)
	}
	if exists, err := fs.Exists(ctx, "folder"); err != nil || exists {
		t.Fatalf("directory: exists=%v err=%v", exists, err)
	}
	if _, err := fs.Exists(ctx, "../escape.txt"); err == nil {
		t.Fatal("Exists should reject path traversal")
	}
}

func TestLocalFilesystemRoundTripAndTestConnection(t *testing.T) {
	base := t.TempDir()
	fs, err := newLocalFilesystem(VolumeConfig{Name: "local", Type: "local", Config: map[string]any{"path": base}})
	if err != nil {
		t.Fatalf("newLocalFilesystem: %v", err)
	}
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "nested/file.txt"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	dst := filepath.Join(t.TempDir(), "downloaded.txt")
	if err := fs.GetFile(ctx, "nested/file.txt", dst); err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "hello" {
		t.Fatalf("downloaded content = %q, err = %v", data, err)
	}
	if err := fs.DeleteFile(ctx, "nested/file.txt"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	// Deleting a missing file is not an error.
	if err := fs.DeleteFile(ctx, "nested/file.txt"); err != nil {
		t.Fatalf("DeleteFile missing: %v", err)
	}
	if err := fs.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".databasement-probe-") {
			t.Fatalf("probe file was left behind: %s", entry.Name())
		}
	}
}

type flakyFilesystem struct {
	failures atomic.Int32
	calls    atomic.Int32
}

func (f *flakyFilesystem) PutFile(context.Context, string, string) error {
	if f.calls.Add(1) <= f.failures.Load() {
		return errors.New("transient failure")
	}
	return nil
}

func (f *flakyFilesystem) GetFile(context.Context, string, string) error { return nil }

func (f *flakyFilesystem) OpenReader(context.Context, string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (f *flakyFilesystem) DeleteFile(context.Context, string) error { return nil }
func (f *flakyFilesystem) Exists(context.Context, string) (bool, error) {
	return false, nil
}
func (f *flakyFilesystem) TestConnection(context.Context) error { return nil }

func TestPutFileWithRetrySucceedsAfterFailures(t *testing.T) {
	fs := &flakyFilesystem{}
	fs.failures.Store(2)
	err := putFileWithRetry(context.Background(), fs, "local", "remote", uploadPolicy{attempts: 3, backoff: time.Millisecond})
	if err != nil {
		t.Fatalf("putFileWithRetry: %v", err)
	}
	if calls := fs.calls.Load(); calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestPutFileWithRetryExhaustsAttempts(t *testing.T) {
	fs := &flakyFilesystem{}
	fs.failures.Store(10)
	err := putFileWithRetry(context.Background(), fs, "local", "remote", uploadPolicy{attempts: 3, backoff: time.Millisecond})
	if err == nil {
		t.Fatal("expected an error after exhausting attempts")
	}
	if !strings.Contains(err.Error(), "3 attempt") {
		t.Fatalf("error should mention attempts: %v", err)
	}
	if calls := fs.calls.Load(); calls != 3 {
		t.Fatalf("calls = %d, want 3", calls)
	}
}

func TestPutFileWithRetryStopsOnContextCancel(t *testing.T) {
	fs := &flakyFilesystem{}
	fs.failures.Store(10)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(10 * time.Millisecond)
		cancel()
	}()
	started := time.Now()
	err := putFileWithRetry(ctx, fs, "local", "remote", uploadPolicy{attempts: 10, backoff: time.Second})
	if err == nil {
		t.Fatal("expected an error when the context is cancelled")
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("retry kept sleeping after cancel: %v", elapsed)
	}
	if calls := fs.calls.Load(); calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
}

func TestUploadPolicyFromEnv(t *testing.T) {
	t.Setenv("DATABASEMENT_UPLOAD_ATTEMPTS", "")
	t.Setenv("DATABASEMENT_UPLOAD_RETRY_BACKOFF", "")
	policy := uploadPolicyFromEnv()
	if policy.attempts != defaultUploadAttempts || policy.backoff != defaultUploadBackoff {
		t.Fatalf("unexpected defaults: %+v", policy)
	}

	t.Setenv("DATABASEMENT_UPLOAD_ATTEMPTS", "5")
	t.Setenv("DATABASEMENT_UPLOAD_RETRY_BACKOFF", "2s")
	policy = uploadPolicyFromEnv()
	if policy.attempts != 5 || policy.backoff != 2*time.Second {
		t.Fatalf("env not applied: %+v", policy)
	}

	// Invalid values are ignored.
	t.Setenv("DATABASEMENT_UPLOAD_ATTEMPTS", "nope")
	t.Setenv("DATABASEMENT_UPLOAD_RETRY_BACKOFF", "-1s")
	policy = uploadPolicyFromEnv()
	if policy.attempts != defaultUploadAttempts || policy.backoff != defaultUploadBackoff {
		t.Fatalf("invalid env should fall back to defaults: %+v", policy)
	}
}

func TestFilesystemFor(t *testing.T) {
	dir := t.TempDir()
	for _, volType := range []string{"", "local"} {
		fs, err := filesystemFor(VolumeConfig{Name: "local", Type: volType, Config: map[string]any{"path": dir}})
		if err != nil {
			t.Fatalf("filesystemFor(%q): %v", volType, err)
		}
		if _, ok := fs.(*localFilesystem); !ok {
			t.Fatalf("filesystemFor(%q) returned %T", volType, fs)
		}
	}
	if _, err := filesystemFor(VolumeConfig{Name: "local", Type: "local", Config: map[string]any{}}); err == nil {
		t.Fatal("local volume without path should fail")
	}
	sftpFS, err := filesystemFor(VolumeConfig{
		Name: "sftp",
		Type: "sftp",
		Config: map[string]any{
			"host": "example.com", "username": "user", "password": "pass",
		},
	})
	if err != nil {
		t.Fatalf("filesystemFor(sftp): %v", err)
	}
	if _, ok := sftpFS.(*sftpFilesystem); !ok {
		t.Fatalf("filesystemFor(sftp) returned %T", sftpFS)
	}
	if _, err := filesystemFor(VolumeConfig{Name: "ftp", Type: "ftp"}); err == nil {
		t.Fatal("ftp volume type should be rejected")
	}
	if _, err := filesystemFor(VolumeConfig{Name: "mystery", Type: "mystery"}); err == nil {
		t.Fatal("mystery volume type should be rejected")
	}
}

func TestPublicWrappersUseFactory(t *testing.T) {
	ctx := context.Background()
	vol := VolumeConfig{Name: "ftp", Type: "ftp"}
	if err := PutFile(ctx, vol, "a", "b"); err == nil {
		t.Fatal("PutFile should reject unsupported volume type")
	}
	if err := GetFile(ctx, vol, "a", "b"); err == nil {
		t.Fatal("GetFile should reject unsupported volume type")
	}
	if _, err := OpenReader(ctx, vol, "a"); err == nil {
		t.Fatal("OpenReader should reject unsupported volume type")
	}
	if err := DeleteFile(ctx, vol, "a"); err == nil {
		t.Fatal("DeleteFile should reject unsupported volume type")
	}
	if _, err := FileExists(ctx, vol, "a"); err == nil {
		t.Fatal("FileExists should reject unsupported volume type")
	}
	if err := TestVolume(ctx, vol); err == nil {
		t.Fatal("TestVolume should reject unsupported volume type")
	}
}

func TestSftpFilesystemRejectsMissingCredentials(t *testing.T) {
	vol := VolumeConfig{
		Name:   "sftp",
		Type:   "sftp",
		Config: map[string]any{"host": "example.com", "username": "user"},
	}
	_, err := newSftpFilesystem(vol)
	if err == nil {
		t.Fatal("newSftpFilesystem should reject missing password and private_key")
	}
}

func TestSftpFilesystemRejectsInvalidPort(t *testing.T) {
	vol := VolumeConfig{
		Name:   "sftp",
		Type:   "sftp",
		Config: map[string]any{"host": "example.com", "username": "user", "password": "pass", "port": 70000},
	}
	_, err := newSftpFilesystem(vol)
	if err == nil {
		t.Fatal("newSftpFilesystem should reject invalid port")
	}
}

func TestSftpFilesystemRejectsInvalidTimeout(t *testing.T) {
	vol := VolumeConfig{
		Name:   "sftp",
		Type:   "sftp",
		Config: map[string]any{"host": "example.com", "username": "user", "password": "pass", "timeout": 0},
	}
	_, err := newSftpFilesystem(vol)
	if err == nil {
		t.Fatal("newSftpFilesystem should reject invalid timeout")
	}
}

func TestSftpFilesystemRejectsPathTraversalInRoot(t *testing.T) {
	vol := VolumeConfig{
		Name:   "sftp",
		Type:   "sftp",
		Config: map[string]any{"host": "example.com", "username": "user", "password": "pass", "root": "../escape"},
	}
	_, err := newSftpFilesystem(vol)
	if err == nil {
		t.Fatal("newSftpFilesystem should reject path traversal in root")
	}
}

func TestSftpFilesystemRejectsBothPasswordAndPrivateKey(t *testing.T) {
	vol := VolumeConfig{
		Name:   "sftp",
		Type:   "sftp",
		Config: map[string]any{"host": "example.com", "username": "user", "password": "pass", "private_key": "key"},
	}
	_, err := newSftpFilesystem(vol)
	if err == nil {
		t.Fatal("newSftpFilesystem should reject both password and private_key")
	}
}

func TestSftpFilesystemRejectsEmptyHost(t *testing.T) {
	vol := VolumeConfig{
		Name:   "sftp",
		Type:   "sftp",
		Config: map[string]any{"username": "user", "password": "pass"},
	}
	_, err := newSftpFilesystem(vol)
	if err == nil {
		t.Fatal("newSftpFilesystem should reject empty host")
	}
}

func TestSftpFilesystemRejectsEmptyUsername(t *testing.T) {
	vol := VolumeConfig{
		Name:   "sftp",
		Type:   "sftp",
		Config: map[string]any{"host": "example.com", "password": "pass"},
	}
	_, err := newSftpFilesystem(vol)
	if err == nil {
		t.Fatal("newSftpFilesystem should reject empty username")
	}
}
