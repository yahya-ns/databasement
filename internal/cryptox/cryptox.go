// Package cryptox provides symmetric encryption for secrets stored in the
// database and token/password helpers.
package cryptox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const prefix = "v1:"

// Cipher encrypts and decrypts short secret strings with AES-256-GCM.
type Cipher struct {
	aead cipher.AEAD
}

// LoadOrCreateKey reads a key from the environment or, when unset, from
// keyPath. If neither exists a new random key is generated and written to
// keyPath with 0600 permissions.
func LoadOrCreateKey(envValue, keyPath string) (*Cipher, error) {
	key, err := LoadOrCreateKeyMaterial(envValue, keyPath)
	if err != nil {
		return nil, err
	}
	return NewCipher(key)
}

// LoadOrCreateKeyMaterial resolves the raw 32-byte key from the environment or
// keyPath (generating and persisting one when neither exists).
func LoadOrCreateKeyMaterial(envValue, keyPath string) ([]byte, error) {
	var key []byte
	if envValue != "" {
		decoded, err := decodeKey(envValue)
		if err != nil {
			return nil, err
		}
		key = decoded
	} else {
		raw, err := os.ReadFile(keyPath)
		switch {
		case err == nil:
			decoded, derr := decodeKey(strings.TrimSpace(string(raw)))
			if derr != nil {
				return nil, fmt.Errorf("read %s: %w", keyPath, derr)
			}
			key = decoded
		case errors.Is(err, os.ErrNotExist):
			key = make([]byte, 32)
			if _, err := io.ReadFull(rand.Reader, key); err != nil {
				return nil, fmt.Errorf("generate app key: %w", err)
			}
			if err := os.MkdirAll(filepath.Dir(keyPath), 0o750); err != nil {
				return nil, fmt.Errorf("create key dir: %w", err)
			}
			if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)), 0o600); err != nil {
				return nil, fmt.Errorf("write %s: %w", keyPath, err)
			}
		default:
			return nil, fmt.Errorf("read %s: %w", keyPath, err)
		}
	}
	return key, nil
}

func decodeKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	for _, decoder := range []func(string) ([]byte, error){
		func(s string) ([]byte, error) { return hex.DecodeString(s) },
		func(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) },
	} {
		if decoded, err := decoder(value); err == nil && len(decoded) == 32 {
			return decoded, nil
		}
	}
	if len(value) == 32 {
		return []byte(value), nil
	}
	// Any other non-empty value is stretched deterministically so operators can
	// still supply a passphrase, though a 32-byte hex key is recommended.
	sum := sha256.Sum256([]byte(value))
	return sum[:], nil
}

// NewCipher creates a cipher from a 32-byte key.
func NewCipher(key []byte) (*Cipher, error) {
	if len(key) != 32 {
		return nil, errors.New("app key must be exactly 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

// Encrypt returns an opaque "v1:" prefixed string. Empty input stays empty.
func (c *Cipher) Encrypt(plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	nonce := make([]byte, c.aead.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := c.aead.Seal(nonce, nonce, []byte(plaintext), nil)
	return prefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt reverses Encrypt. Empty or unprefixed values are returned unchanged
// so databases created before encryption was added keep working.
func (c *Cipher) Decrypt(value string) (string, error) {
	if value == "" || !strings.HasPrefix(value, prefix) {
		return value, nil
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, prefix))
	if err != nil {
		return "", fmt.Errorf("decode secret: %w", err)
	}
	ns := c.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("secret is truncated")
	}
	plain, err := c.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", fmt.Errorf("decrypt secret: %w", err)
	}
	return string(plain), nil
}

// RandomToken returns n random bytes URL-safe (hex encoded here for simplicity).
func RandomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := io.ReadFull(rand.Reader, buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// HashToken returns the SHA-256 hex digest used to store session, API and
// agent tokens at rest.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
