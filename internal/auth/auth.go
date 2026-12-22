// Package auth provides password hashing and opaque token helpers.
package auth

import (
	"fmt"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"databasement/internal/cryptox"
)

const (
	// SessionCookie is the name of the session cookie.
	SessionCookie = "databasement_session"
	// SessionTTL is how long a login session stays valid.
	SessionTTL = 30 * 24 * time.Hour
)

// HashPassword returns a bcrypt hash of password.
func HashPassword(password string) (string, error) {
	if len(password) < 8 {
		return "", fmt.Errorf("password must be at least 8 characters")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return string(hash), nil
}

// CheckPassword reports whether password matches hash.
func CheckPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

// NewToken returns a random URL-safe token (hex) and its stored hash.
func NewToken() (raw string, hash string, err error) {
	raw, err = cryptox.RandomToken(32)
	if err != nil {
		return "", "", err
	}
	return raw, cryptox.HashToken(raw), nil
}

// NewSessionToken returns a random session token and its stored hash.
func NewSessionToken() (raw string, hash string, err error) {
	return NewToken()
}

// NormalizeEmail trims and lowercases an email address.
func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}
