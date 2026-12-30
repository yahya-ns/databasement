package config

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestLoadMailConfigFromEnv(t *testing.T) {
	t.Setenv("DATABASEMENT_DATA_DIR", t.TempDir())
	t.Setenv("DATABASEMENT_MAIL_HOST", "smtp.example.com")
	t.Setenv("DATABASEMENT_MAIL_PORT", "587")
	t.Setenv("DATABASEMENT_MAIL_USERNAME", "user")
	t.Setenv("DATABASEMENT_MAIL_PASSWORD", "secret")
	t.Setenv("DATABASEMENT_MAIL_SCHEME", "smtp")
	t.Setenv("DATABASEMENT_MAIL_FROM_ADDRESS", "alerts@example.com")
	t.Setenv("DATABASEMENT_MAIL_FROM_NAME", "Databasement")
	t.Setenv("DATABASEMENT_MAIL_TIMEOUT", "20")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	m := cfg.Mail
	if m.Host != "smtp.example.com" || m.Port != 587 || m.Username != "user" || m.Password != "secret" ||
		m.Scheme != "smtp" || m.FromAddress != "alerts@example.com" || m.FromName != "Databasement" || m.Timeout.Seconds() != 20 {
		t.Fatalf("unexpected mail config: %+v", m)
	}
}

func TestLoadPreviousAppKeysFromEnv(t *testing.T) {
	t.Setenv("DATABASEMENT_DATA_DIR", t.TempDir())
	t.Setenv("DATABASEMENT_APP_PREVIOUS_KEYS", " key-one , ,key-two, ")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if len(cfg.PreviousAppKeys) != 2 || cfg.PreviousAppKeys[0] != "key-one" || cfg.PreviousAppKeys[1] != "key-two" {
		t.Fatalf("unexpected previous keys: %#v", cfg.PreviousAppKeys)
	}
	if got := parseKeyList(" , "); len(got) != 0 {
		t.Fatalf("blank list should be empty, got %#v", got)
	}
}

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
