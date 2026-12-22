package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"

	"databasement/internal/testutil"
)

func startTestSftpServer(t *testing.T, username, password string, keys ...ssh.PublicKey) (*testutil.SFTPServer, string) {
	t.Helper()
	root := t.TempDir()
	srv := testutil.StartSFTPServer(t, root, username, password, keys...)
	return srv, testutil.SFTPPathForLocal(root)
}

func sftpTestVolume(srv *testutil.SFTPServer, root string, extra map[string]any) VolumeConfig {
	cfg := map[string]any{
		"host":     srv.Host,
		"port":     srv.Port,
		"username": srv.Username,
		"root":     root,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return VolumeConfig{Name: "sftp", Type: "sftp", Config: cfg}
}

func probeEntries(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if strings.HasPrefix(name, ".databasement-probe-") || strings.HasSuffix(name, ".part") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk root: %v", err)
	}
	return found
}

func TestSftpFilesystemRoundTripAndTestConnection(t *testing.T) {
	srv, root := startTestSftpServer(t, "backup", "secret-pass")
	fs, err := newSftpFilesystem(sftpTestVolume(srv, root, map[string]any{"password": "secret-pass"}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	ctx := context.Background()

	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("hello-sftp"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "nested/dir/archive.txt"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	localStored := filepath.Join(srv.Root, "nested", "dir", "archive.txt")
	data, err := os.ReadFile(localStored)
	if err != nil || string(data) != "hello-sftp" {
		t.Fatalf("stored file content = %q, err = %v", data, err)
	}

	exists, err := fs.Exists(ctx, "nested/dir/archive.txt")
	if err != nil || !exists {
		t.Fatalf("Exists(present) = %v, %v", exists, err)
	}
	exists, err = fs.Exists(ctx, "nested/dir/missing.txt")
	if err != nil || exists {
		t.Fatalf("Exists(missing) = %v, %v", exists, err)
	}
	if err := os.MkdirAll(filepath.Join(srv.Root, "folder"), 0o750); err != nil {
		t.Fatal(err)
	}
	exists, err = fs.Exists(ctx, "folder")
	if err != nil || exists {
		t.Fatalf("directory should not count as stored file: exists=%v err=%v", exists, err)
	}

	reader, err := fs.OpenReader(ctx, "nested/dir/archive.txt")
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	streamed, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || string(streamed) != "hello-sftp" {
		t.Fatalf("OpenReader content = %q readErr=%v closeErr=%v", streamed, readErr, closeErr)
	}

	dst := filepath.Join(t.TempDir(), "downloaded.txt")
	if err := fs.GetFile(ctx, "nested/dir/archive.txt", dst); err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	if data, err := os.ReadFile(dst); err != nil || string(data) != "hello-sftp" {
		t.Fatalf("downloaded content = %q, err = %v", data, err)
	}

	if err := fs.DeleteFile(ctx, "nested/dir/archive.txt"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if _, err := os.Stat(localStored); !os.IsNotExist(err) {
		t.Fatalf("remote file still exists after delete: %v", err)
	}
	if err := fs.DeleteFile(ctx, "nested/dir/archive.txt"); err != nil {
		t.Fatalf("DeleteFile missing: %v", err)
	}

	if err := fs.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	if leftovers := probeEntries(t, srv.Root); len(leftovers) != 0 {
		t.Fatalf("probe or partial files left behind: %v", leftovers)
	}
}

func TestSftpPathTraversalAndRootContainment(t *testing.T) {
	fs := &sftpFilesystem{name: "sftp", root: "/data/backups"}
	for _, name := range []string{"../escape.txt", "..\\escape.txt", "/etc/passwd", "", ".", "a/../../escape"} {
		if _, err := fs.target(name); err == nil {
			t.Fatalf("target(%q) should be rejected", name)
		}
	}
	target, err := fs.target("nested/dir/file.txt")
	if err != nil {
		t.Fatalf("safe name rejected: %v", err)
	}
	if target != "/data/backups/nested/dir/file.txt" {
		t.Fatalf("target = %q", target)
	}
	rootFS := &sftpFilesystem{name: "sftp", root: "/"}
	target, err = rootFS.target("sub/file.txt")
	if err != nil || target != "/sub/file.txt" {
		t.Fatalf("root target = %q err=%v", target, err)
	}

	srv, root := startTestSftpServer(t, "backup", "secret-pass")
	sshFS, err := newSftpFilesystem(sftpTestVolume(srv, root, map[string]any{"password": "secret-pass"}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	src := filepath.Join(t.TempDir(), "src.txt")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sshFS.PutFile(context.Background(), src, "../escape.txt"); err == nil {
		t.Fatal("PutFile should reject path traversal")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(srv.Root), "escape.txt")); !os.IsNotExist(err) {
		t.Fatalf("file escaped remote root: %v", err)
	}
}

func TestSftpWrongPasswordDoesNotLeakSecret(t *testing.T) {
	srv, root := startTestSftpServer(t, "backup", "correct-pass")
	fs, err := newSftpFilesystem(sftpTestVolume(srv, root, map[string]any{"password": "wrong-password"}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	err = fs.TestConnection(context.Background())
	if err == nil {
		t.Fatal("TestConnection should fail with a wrong password")
	}
	if strings.Contains(err.Error(), "wrong-password") || strings.Contains(err.Error(), "correct-pass") {
		t.Fatalf("error leaked the password: %v", err)
	}
}

func TestSftpPrivateKeyAuth(t *testing.T) {
	_, pub, privateKey := testutil.NewSSHKey(t, "")
	srv, root := startTestSftpServer(t, "keyuser", "", pub)
	fs, err := newSftpFilesystem(sftpTestVolume(srv, root, map[string]any{"private_key": privateKey}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	if err := fs.TestConnection(context.Background()); err != nil {
		t.Fatalf("private key TestConnection: %v", err)
	}

	src := filepath.Join(t.TempDir(), "src.txt")
	if err := os.WriteFile(src, []byte("key-data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(context.Background(), src, "key/file.txt"); err != nil {
		t.Fatalf("private key PutFile: %v", err)
	}
	if leftovers := probeEntries(t, srv.Root); len(leftovers) != 0 {
		t.Fatalf("probe or partial files left behind: %v", leftovers)
	}
}

func TestSftpEncryptedPrivateKeyWithPassphrase(t *testing.T) {
	_, pub, privateKey := testutil.NewSSHKey(t, "key-passphrase")
	srv, root := startTestSftpServer(t, "keyuser", "", pub)
	fs, err := newSftpFilesystem(sftpTestVolume(srv, root, map[string]any{
		"private_key":    privateKey,
		"key_passphrase": "key-passphrase",
	}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	if err := fs.TestConnection(context.Background()); err != nil {
		t.Fatalf("encrypted private key TestConnection: %v", err)
	}

	noPass, err := newSftpFilesystem(sftpTestVolume(srv, root, map[string]any{"private_key": privateKey}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	err = noPass.TestConnection(context.Background())
	if err == nil {
		t.Fatal("encrypted key without passphrase should fail")
	}
	if strings.Contains(err.Error(), "key-passphrase") || strings.Contains(err.Error(), "PRIVATE KEY") {
		t.Fatalf("error leaked key material: %v", err)
	}

	wrongPass, err := newSftpFilesystem(sftpTestVolume(srv, root, map[string]any{
		"private_key":    privateKey,
		"key_passphrase": "wrong-passphrase",
	}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	err = wrongPass.TestConnection(context.Background())
	if err == nil {
		t.Fatal("encrypted key with wrong passphrase should fail")
	}
	if strings.Contains(err.Error(), "wrong-passphrase") || strings.Contains(err.Error(), "PRIVATE KEY") {
		t.Fatalf("error leaked key material: %v", err)
	}
}

func TestSftpTestConnectionFailsAndCleansUpWhenRootBlocked(t *testing.T) {
	srv, root := startTestSftpServer(t, "backup", "secret-pass")
	blocked := filepath.Join(t.TempDir(), "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	fs, err := newSftpFilesystem(sftpTestVolume(srv, testutil.SFTPPathForLocal(blocked)+"/sub", map[string]any{"password": "secret-pass"}))
	if err != nil {
		t.Fatalf("newSftpFilesystem: %v", err)
	}
	if err := fs.TestConnection(context.Background()); err == nil {
		t.Fatal("TestConnection should fail on a blocked root")
	}
	if leftovers := probeEntries(t, srv.Root); len(leftovers) != 0 {
		t.Fatalf("probe or partial files left behind: %v", leftovers)
	}
	_ = root
}

func TestSftpFilesystemExtraValidation(t *testing.T) {
	cases := []struct {
		name   string
		config map[string]any
	}{
		{"fractional port", map[string]any{"host": "h", "username": "u", "password": "p", "port": 22.5}},
		{"fractional timeout", map[string]any{"host": "h", "username": "u", "password": "p", "timeout": 1.5}},
		{"negative port", map[string]any{"host": "h", "username": "u", "password": "p", "port": -1}},
		{"root backslash", map[string]any{"host": "h", "username": "u", "password": "p", "root": `\\server\\share`}},
		{"root nul", map[string]any{"host": "h", "username": "u", "password": "p", "root": "/data\x00/evil"}},
		{"root too long", map[string]any{"host": "h", "username": "u", "password": "p", "root": "/" + strings.Repeat("a", 500)}},
	}
	for _, tc := range cases {
		_, err := newSftpFilesystem(VolumeConfig{Name: tc.name, Type: "sftp", Config: tc.config})
		if err == nil {
			t.Fatalf("%s should be rejected", tc.name)
		}
	}
}
