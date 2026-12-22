package api_test

import (
	"context"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"databasement/internal/api"
	"databasement/internal/cryptox"
	"databasement/internal/mail"
)

type sentMail struct {
	To      []string
	Subject string
	HTML    string
}

type mailCapture struct {
	mu   sync.Mutex
	sent []sentMail
}

func (c *mailCapture) send(_ context.Context, _ mail.Config, msg mail.Message) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, sentMail{To: msg.To, Subject: msg.Subject, HTML: msg.HTML})
	return nil
}

func (c *mailCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.sent)
}

func (c *mailCapture) last(t *testing.T) sentMail {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.sent) == 0 {
		t.Fatal("expected at least one email to be sent")
	}
	return c.sent[len(c.sent)-1]
}

func tokenFromEmail(t *testing.T, body, path string) string {
	t.Helper()
	re := regexp.MustCompile(`https://app\.example\.com` + regexp.QuoteMeta(path) + `\?[^"]*`)
	link := re.FindString(body)
	if link == "" {
		t.Fatalf("no %s link in email:\n%s", path, body)
	}
	raw := strings.ReplaceAll(link, "&amp;", "&")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse link %q: %v", raw, err)
	}
	token := u.Query().Get("token")
	if token == "" {
		t.Fatalf("missing token in %q", raw)
	}
	return token
}

func TestPasswordResetFlow(t *testing.T) {
	capture := &mailCapture{}
	e := newTestEnvWith(t, func(d *api.Deps) {
		d.AppURL = "https://app.example.com"
		d.SendMail = capture.send
	})
	admin, _ := e.setupAdmin()

	// Setup admin is verified and no mail is sent for the first account.
	if capture.count() != 0 {
		t.Fatalf("setup should not send mail, got %d", capture.count())
	}
	st, raw, _ := e.do(admin, http.MethodGet, "/api/v1/auth/state", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	adminUser := fieldObj(t, decodeObj(t, raw), "user")
	if adminUser["email_verified_at"] == nil {
		t.Fatalf("setup admin should be verified: %v", adminUser)
	}

	// Creating a user sends a verification email.
	e.createUser(admin, map[string]any{
		"name": "Bob", "email": "bob@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	if capture.count() != 1 || capture.last(t).Subject != "Verify your email address" {
		t.Fatalf("expected verification email, got %d: %+v", capture.count(), capture.last(t))
	}

	// Unknown address returns the same generic response and sends no email.
	before := capture.count()
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/forgot-password", map[string]any{"email": "nobody@example.com"}, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if capture.count() != before {
		t.Fatalf("unknown address must not trigger an email")
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/forgot-password", map[string]any{"email": "not-an-email"}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Known address receives a reset email.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/forgot-password", map[string]any{"email": "bob@example.com"}, nil)
	requireStatus(t, st, http.StatusOK, raw)
	resetMail := capture.last(t)
	if resetMail.Subject != "Reset your password" {
		t.Fatalf("unexpected reset subject: %q", resetMail.Subject)
	}
	resetToken := tokenFromEmail(t, resetMail.HTML, "/reset-password")

	// Existing session is logged in before the reset.
	userClient, _ := e.login("bob@example.com", "password123")
	st, raw, _ = e.do(userClient, http.MethodGet, "/api/v1/tokens", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)

	// Validation failures do not consume the token.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/reset-password", map[string]any{
		"token": resetToken, "email": "bob@example.com", "password": "newpassword", "password_confirmation": "mismatch",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/reset-password", map[string]any{
		"token": "wrong", "email": "bob@example.com", "password": "newpassword", "password_confirmation": "newpassword",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Valid token resets the password, invalidates sessions and cannot be reused.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/reset-password", map[string]any{
		"token": resetToken, "email": "bob@example.com", "password": "newpassword", "password_confirmation": "newpassword",
	}, nil)
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(userClient, http.MethodGet, "/api/v1/tokens", nil, nil)
	requireStatus(t, st, http.StatusUnauthorized, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/reset-password", map[string]any{
		"token": resetToken, "email": "bob@example.com", "password": "anotherpass", "password_confirmation": "anotherpass",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Old password fails, new password works.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/login", map[string]any{"email": "bob@example.com", "password": "password123"}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	e.login("bob@example.com", "newpassword")

	// Expired tokens are rejected.
	if err := e.st.CreatePasswordResetToken("bob@example.com", cryptox.HashToken("expiredtoken"), time.Now().UTC().Add(-time.Minute)); err != nil {
		t.Fatalf("seed expired token: %v", err)
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/reset-password", map[string]any{
		"token": "expiredtoken", "email": "bob@example.com", "password": "expiredpass", "password_confirmation": "expiredpass",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
}

func TestEmailVerificationFlow(t *testing.T) {
	capture := &mailCapture{}
	e := newTestEnvWith(t, func(d *api.Deps) {
		d.AppURL = "https://app.example.com"
		d.SendMail = capture.send
	})
	admin, _ := e.setupAdmin()
	created := e.createUser(admin, map[string]any{
		"name": "Carol", "email": "carol@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	if created["email_verified_at"] != nil {
		t.Fatalf("new user should start unverified: %v", created)
	}
	oldToken := tokenFromEmail(t, capture.last(t).HTML, "/verify-email")

	// Resend requires authentication.
	st, raw, _ := e.do(newJarClient(), http.MethodPost, "/api/v1/auth/email/verification-notification", nil, nil)
	requireStatus(t, st, http.StatusUnauthorized, raw)

	userClient, state := e.login("carol@example.com", "password123")
	userObj := fieldObj(t, state, "user")
	if userObj["email_verified_at"] != nil {
		t.Fatalf("logged in user should still be unverified: %v", userObj)
	}

	// Resending issues a fresh token and invalidates the old one.
	st, raw, _ = e.do(userClient, http.MethodPost, "/api/v1/auth/email/verification-notification", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	newToken := tokenFromEmail(t, capture.last(t).HTML, "/verify-email")
	if newToken == oldToken {
		t.Fatalf("resend should issue a new token")
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/verify-email", map[string]any{"token": oldToken}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// The new token verifies the account exactly once.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/verify-email", map[string]any{"token": newToken}, nil)
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/verify-email", map[string]any{"token": newToken}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	st, raw, _ = e.do(userClient, http.MethodGet, "/api/v1/auth/state", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	userObj = fieldObj(t, decodeObj(t, raw), "user")
	if userObj["email_verified_at"] == nil {
		t.Fatalf("user should be verified after confirmation: %v", userObj)
	}

	// Resending once verified is a no-op.
	sent := capture.count()
	st, raw, _ = e.do(userClient, http.MethodPost, "/api/v1/auth/email/verification-notification", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["already_verified"] != true || capture.count() != sent {
		t.Fatalf("verified user should not receive another email")
	}
}
