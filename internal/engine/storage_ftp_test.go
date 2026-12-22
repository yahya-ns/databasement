package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/testutil"
)

func ftpTestVolume(srv *testutil.FTPServer, root string, extra map[string]any) VolumeConfig {
	cfg := map[string]any{
		"host": srv.Host, "port": srv.Port, "username": srv.Username, "password": srv.Password, "root": root,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return VolumeConfig{Name: "ftp", Type: "ftp", Config: cfg}
}

func TestFtpFilesystemRoundTripAndTestConnection(t *testing.T) {
	root := t.TempDir()
	srv := testutil.StartFTPServer(t, root, "backup", "secret-pass")
	for _, passive := range []bool{true, false} {
		name := "passive"
		if !passive {
			name = "active"
		}
		t.Run(name, func(t *testing.T) {
			fs, err := newFtpFilesystem(ftpTestVolume(srv, "/backups", map[string]any{"passive": passive}))
			if err != nil {
				t.Fatalf("newFtpFilesystem: %v", err)
			}
			ctx := context.Background()
			src := filepath.Join(t.TempDir(), "source.txt")
			if err := os.WriteFile(src, []byte("hello-ftp"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := fs.PutFile(ctx, src, "nested/dir/archive.txt"); err != nil {
				t.Fatalf("PutFile: %v", err)
			}
			data, err := os.ReadFile(filepath.Join(root, "backups", "nested", "dir", "archive.txt"))
			if err != nil || string(data) != "hello-ftp" {
				t.Fatalf("stored content = %q err=%v", data, err)
			}
			exists, err := fs.Exists(ctx, "nested/dir/archive.txt")
			if err != nil || !exists {
				t.Fatalf("Exists(present) = %v,%v", exists, err)
			}
			exists, err = fs.Exists(ctx, "nested/dir/missing.txt")
			if err != nil || exists {
				t.Fatalf("Exists(missing) = %v,%v", exists, err)
			}
			reader, err := fs.OpenReader(ctx, "nested/dir/archive.txt")
			if err != nil {
				t.Fatalf("OpenReader: %v", err)
			}
			streamed, readErr := io.ReadAll(reader)
			closeErr := reader.Close()
			if readErr != nil || closeErr != nil || string(streamed) != "hello-ftp" {
				t.Fatalf("reader = %q readErr=%v closeErr=%v", streamed, readErr, closeErr)
			}
			dst := filepath.Join(t.TempDir(), "downloaded.txt")
			if err := fs.GetFile(ctx, "nested/dir/archive.txt", dst); err != nil {
				t.Fatalf("GetFile: %v", err)
			}
			if data, err := os.ReadFile(dst); err != nil || string(data) != "hello-ftp" {
				t.Fatalf("downloaded = %q err=%v", data, err)
			}
			if err := fs.DeleteFile(ctx, "nested/dir/archive.txt"); err != nil {
				t.Fatalf("DeleteFile: %v", err)
			}
			if err := fs.DeleteFile(ctx, "nested/dir/archive.txt"); err != nil {
				t.Fatalf("DeleteFile missing: %v", err)
			}
			if err := fs.TestConnection(ctx); err != nil {
				t.Fatalf("TestConnection: %v", err)
			}
		})
	}
	if leftovers := probeEntries(t, root); len(leftovers) != 0 {
		t.Fatalf("probe or partial files left behind: %v", leftovers)
	}
}

func TestFtpTLS(t *testing.T) {
	root := t.TempDir()
	srv := testutil.StartFTPServerTLS(t, root, "backup", "secret-pass")
	fs, err := newFtpFilesystem(ftpTestVolume(srv, "/", map[string]any{"ssl": true}))
	if err != nil {
		t.Fatalf("newFtpFilesystem: %v", err)
	}
	if err := fs.TestConnection(context.Background()); err != nil {
		t.Fatalf("TLS TestConnection: %v", err)
	}
	if leftovers := probeEntries(t, root); len(leftovers) != 0 {
		t.Fatalf("probe or partial files left behind: %v", leftovers)
	}
}

func TestFtpPathTraversalAndRootContainment(t *testing.T) {
	fs, err := newFtpFilesystem(VolumeConfig{Name: "ftp", Type: "ftp", Config: map[string]any{
		"host": "h", "username": "u", "password": "p", "root": "/data/backups",
	}})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"../escape.txt", "..\\escape.txt", "/etc/passwd", "", ".", "a/../../escape"} {
		if _, err := fs.target(name); err == nil {
			t.Fatalf("target(%q) should be rejected", name)
		}
	}
	target, err := fs.target("nested/dir/file.txt")
	if err != nil || target != "/data/backups/nested/dir/file.txt" {
		t.Fatalf("target = %q err=%v", target, err)
	}
}

func TestFtpWrongPasswordDoesNotLeakSecret(t *testing.T) {
	root := t.TempDir()
	srv := testutil.StartFTPServer(t, root, "backup", "correct-pass")
	fs, err := newFtpFilesystem(ftpTestVolume(srv, "/", map[string]any{"password": "wrong-password"}))
	if err != nil {
		t.Fatalf("newFtpFilesystem: %v", err)
	}
	err = fs.TestConnection(context.Background())
	if err == nil {
		t.Fatal("TestConnection should fail with a wrong password")
	}
	if strings.Contains(err.Error(), "wrong-password") || strings.Contains(err.Error(), "correct-pass") {
		t.Fatalf("error leaked password: %v", err)
	}
}

func TestFtpFilesystemExtraValidation(t *testing.T) {
	cases := []struct {
		name   string
		config map[string]any
	}{
		{"missing host", map[string]any{"username": "u", "password": "p"}},
		{"missing username", map[string]any{"host": "h", "password": "p"}},
		{"missing password", map[string]any{"host": "h", "username": "u"}},
		{"fractional port", map[string]any{"host": "h", "username": "u", "password": "p", "port": 21.5}},
		{"negative port", map[string]any{"host": "h", "username": "u", "password": "p", "port": -1}},
		{"timeout too high", map[string]any{"host": "h", "username": "u", "password": "p", "timeout": 301}},
		{"root traversal", map[string]any{"host": "h", "username": "u", "password": "p", "root": "/a/../b"}},
	}
	for _, tc := range cases {
		_, err := newFtpFilesystem(VolumeConfig{Name: tc.name, Type: "ftp", Config: tc.config})
		if err == nil {
			t.Fatalf("%s should be rejected", tc.name)
		}
	}
}
