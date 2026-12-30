package cryptox

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCipherFromValueParsesSupportedKeyFormats(t *testing.T) {
	raw := make([]byte, 32)
	for i := range raw {
		raw[i] = byte(i + 1)
	}
	hexKey := hex.EncodeToString(raw)
	base64Key := base64.StdEncoding.EncodeToString(raw)
	for name, value := range map[string]string{
		"hex":           hexKey,
		"base64":        base64Key,
		"base64-prefix": "base64:" + base64Key,
		"raw32":         string(raw),
	} {
		cipher, err := CipherFromValue(value)
		if err != nil {
			t.Fatalf("%s: CipherFromValue: %v", name, err)
		}
		encrypted, err := cipher.Encrypt("secret")
		if err != nil {
			t.Fatalf("%s: encrypt: %v", name, err)
		}
		if !IsEncrypted(encrypted) {
			t.Fatalf("%s: ciphertext missing prefix: %q", name, encrypted)
		}
		plain, err := cipher.Decrypt(encrypted)
		if err != nil || plain != "secret" {
			t.Fatalf("%s: decrypt = %q, %v", name, plain, err)
		}
	}
	if _, err := CipherFromValue("   "); err == nil {
		t.Fatalf("empty key should be rejected")
	}
}

func TestIsEncryptedOnlyMatchesV1Prefix(t *testing.T) {
	if IsEncrypted("") || IsEncrypted("plain") || IsEncrypted("v2:abc") {
		t.Fatalf("unexpected encrypted classification")
	}
	if !IsEncrypted("v1:abc") {
		t.Fatalf("v1: prefix should be classified as encrypted")
	}
}

func TestLoadKeyMaterialDoesNotCreateMissingKey(t *testing.T) {
	keyPath := filepath.Join(t.TempDir(), "missing.key")
	if _, err := LoadKeyMaterial("", keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("LoadKeyMaterial missing file error = %v, want os.ErrNotExist", err)
	}
	if _, err := os.Stat(keyPath); !os.IsNotExist(err) {
		t.Fatalf("LoadKeyMaterial must not create %s", keyPath)
	}
	key, err := LoadOrCreateKeyMaterial("", keyPath)
	if err != nil {
		t.Fatalf("LoadOrCreateKeyMaterial: %v", err)
	}
	again, err := LoadKeyMaterial("", keyPath)
	if err != nil {
		t.Fatalf("LoadKeyMaterial after create: %v", err)
	}
	if string(key) != string(again) {
		t.Fatalf("loaded key does not match created key")
	}
}
