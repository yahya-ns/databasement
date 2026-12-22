package config

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestResolveBackupEncryptionKey(t *testing.T) {
	appKey := []byte("0123456789abcdef0123456789abcdef")

	got, err := ResolveBackupEncryptionKey("", appKey)
	if err != nil {
		t.Fatalf("empty override: %v", err)
	}
	if want := hex.EncodeToString(appKey); got != want {
		t.Fatalf("empty override = %q, want %q", got, want)
	}

	got, err = ResolveBackupEncryptionKey("custom-passphrase", appKey)
	if err != nil {
		t.Fatalf("plain override: %v", err)
	}
	if got != "custom-passphrase" {
		t.Fatalf("plain override = %q", got)
	}

	// v1-style base64: keys are decoded and hex encoded to stay CLI-safe.
	got, err = ResolveBackupEncryptionKey("base64:dGVzdGtleXRlc3RrZXl0ZXN0a2V5dGVzdGtleXRlc3Q=", appKey)
	if err != nil {
		t.Fatalf("base64 override: %v", err)
	}
	if got != hex.EncodeToString([]byte("testkeytestkeytestkeytestkeytest")) {
		t.Fatalf("base64 override = %q", got)
	}

	if _, err := ResolveBackupEncryptionKey("base64:%%%", appKey); err == nil || !strings.Contains(err.Error(), "base64") {
		t.Fatalf("expected invalid base64 error, got %v", err)
	}
}
