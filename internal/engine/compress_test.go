package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/model"
)

func TestCompressionRoundTrips(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "dump.sql")
	payload := []byte(strings.Repeat("hello database backup\n", 200))
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		kind model.CompressionType
		key  string
	}{
		{model.CompressionGzip, ""},
		{model.CompressionZstd, ""},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			e := New()
			archive := filepath.Join(dir, "archive."+tc.kind.Extension())
			if err := e.compressFile(context.Background(), src, archive, tc.kind, 6, tc.key); err != nil {
				t.Fatalf("compress: %v", err)
			}
			out := filepath.Join(dir, "out-"+string(tc.kind)+".sql")
			if err := e.decompressFile(context.Background(), archive, out, tc.kind, tc.key); err != nil {
				t.Fatalf("decompress: %v", err)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(payload) {
				t.Fatalf("round-trip content mismatch")
			}
		})
	}
}

func TestEncryptedCompressionRoundTrip(t *testing.T) {
	e := New()
	if _, err := e.sevenZipBinary(); err != nil {
		t.Skipf("7-Zip not available: %v", err)
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "dump.sql")
	payload := []byte(strings.Repeat("secret database contents\n", 200))
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "archive.7z")
	key := "0123456789abcdef0123456789abcdef"
	if err := e.compressFile(context.Background(), src, archive, model.CompressionEncrypted, 6, key); err != nil {
		t.Fatalf("compress: %v", err)
	}
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "secret database contents") {
		t.Fatalf("encrypted archive contains plaintext")
	}
	out := filepath.Join(dir, "restored.sql")
	if err := e.decompressFile(context.Background(), archive, out, model.CompressionEncrypted, "wrong-key"); err == nil {
		t.Fatalf("expected wrong password to fail")
	} else if !strings.Contains(strings.ToLower(err.Error()), "wrong encryption key") {
		t.Fatalf("wrong password error is unclear: %v", err)
	}
	if err := e.decompressFile(context.Background(), archive, out, model.CompressionEncrypted, key); err != nil {
		t.Fatalf("decompress: %v", err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(payload) {
		t.Fatalf("round-trip content mismatch")
	}
}

func TestEncryptedCompressionRequiresKey(t *testing.T) {
	e := New()
	src := filepath.Join(t.TempDir(), "dump.sql")
	if err := os.WriteFile(src, []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "archive.7z")
	err := e.compressFile(context.Background(), src, dst, model.CompressionEncrypted, 6, "")
	if err == nil || !strings.Contains(err.Error(), "encryption key") {
		t.Fatalf("expected missing key error, got %v", err)
	}
}
