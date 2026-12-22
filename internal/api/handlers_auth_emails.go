package api

import (
	"context"
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"databasement/internal/auth"
	"databasement/internal/cryptox"
	"databasement/internal/mail"
	"databasement/internal/model"
	"databasement/internal/store"
)

const (
	passwordResetTTL     = time.Hour
	emailVerificationTTL = 24 * time.Hour
)

// authBaseURL returns the public base URL used in emailed links. It prefers
// the configured application URL and otherwise derives it from the request.
func (s *Server) authBaseURL(r *http.Request) string {
	if base := strings.TrimRight(strings.TrimSpace(s.deps.AppURL), "/"); base != "" {
		return base
	}
	scheme := "http"
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	if r.TLS != nil || strings.EqualFold(proto, "https") {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "localhost:2226"
	}
	return scheme + "://" + host
}

func (s *Server) sendAuthMail(ctx context.Context, to, subject, body string) error {
	msg := mail.Message{To: []string{to}, Subject: subject, HTML: body}
	if s.deps.SendMail != nil {
		return s.deps.SendMail(ctx, s.deps.Mail, msg)
	}
	return mail.Send(ctx, s.deps.Mail, msg)
}

func (s *Server) sendPasswordResetEmail(r *http.Request, user *model.User) error {
	raw, hash, err := auth.NewToken()
	if err != nil {
		return err
	}
	email := user.Email
	if err := s.deps.Store.CreatePasswordResetToken(email, hash, time.Now().UTC().Add(passwordResetTTL)); err != nil {
		return err
	}
	link := s.authBaseURL(r) + "/reset-password?token=" + url.QueryEscape(raw) + "&email=" + url.QueryEscape(email)
	body := `<!doctype html><html><body>` +
		`<p>Hello ` + html.EscapeString(user.Name) + `,</p>` +
		`<p>You are receiving this email because we received a password reset request for your account.</p>` +
		`<p><a href="` + html.EscapeString(link) + `">Reset Password</a></p>` +
		`<p>This password reset link will expire in 60 minutes.</p>` +
		`<p>If you did not request a password reset, no further action is required.</p>` +
		`</body></html>`
	return s.sendAuthMail(r.Context(), email, "Reset your password", body)
}

func (s *Server) sendVerificationEmail(r *http.Request, user *model.User) error {
	raw, hash, err := auth.NewToken()
	if err != nil {
		return err
	}
	if err := s.deps.Store.CreateEmailVerificationToken(user.ID, hash, time.Now().UTC().Add(emailVerificationTTL)); err != nil {
		return err
	}
	link := s.authBaseURL(r) + "/verify-email?token=" + url.QueryEscape(raw)
	body := `<!doctype html><html><body>` +
		`<p>Hello ` + html.EscapeString(user.Name) + `,</p>` +
		`<p>Please verify your email address by clicking the link below.</p>` +
		`<p><a href="` + html.EscapeString(link) + `">Verify Email Address</a></p>` +
		`<p>This verification link will expire in 24 hours.</p>` +
		`<p>If you did not create an account, no further action is required.</p>` +
		`</body></html>`
	return s.sendAuthMail(r.Context(), user.Email, "Verify your email address", body)
}

// notifyVerificationEmail issues and sends a verification email, logging any
// failure without interrupting the account operation that triggered it.
func (s *Server) notifyVerificationEmail(r *http.Request, user *model.User) {
	if user.EmailVerifiedAt != "" {
		return
	}
	if err := s.sendVerificationEmail(r, user); err != nil {
		s.deps.Logger.Printf("auth: send verification email for user %d: %v", user.ID, err)
	}
}

func (s *Server) handleForgotPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email string `json:"email"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	email := auth.NormalizeEmail(in.Email)
	if !validEmail(email) {
		writeValidation(w, "Enter a valid email address.")
		return
	}
	user, err := s.deps.Store.GetUserByEmail(email)
	switch {
	case err == nil:
		if err := s.sendPasswordResetEmail(r, user); err != nil {
			// Do not reveal whether the address exists; log the delivery failure.
			s.deps.Logger.Printf("auth: send password reset email for user %d: %v", user.ID, err)
		}
	case store.IsNotFound(err):
		// Always return the same response for unknown addresses.
	default:
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":      true,
		"message": "If an account exists for that email address, a password reset link has been sent.",
	})
}

func (s *Server) handleResetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token                string `json:"token"`
		Email                string `json:"email"`
		Password             string `json:"password"`
		PasswordConfirmation string `json:"password_confirmation"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	email := auth.NormalizeEmail(in.Email)
	if !validEmail(email) {
		writeValidation(w, "Enter a valid email address.")
		return
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		writeValidation(w, "The token field is required.")
		return
	}
	if in.Password != in.PasswordConfirmation {
		writeValidation(w, "The password confirmation does not match.")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeValidation(w, err.Error())
		return
	}
	if err := s.deps.Store.ResetPasswordWithToken(email, cryptox.HashToken(token), hash); err != nil {
		if errors.Is(err, store.ErrInvalidToken) {
			writeValidation(w, "This password reset token is invalid or has expired.")
			return
		}
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleVerifyEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		writeValidation(w, "The token field is required.")
		return
	}
	if _, err := s.deps.Store.VerifyEmailToken(cryptox.HashToken(token)); err != nil {
		if errors.Is(err, store.ErrInvalidToken) {
			writeValidation(w, "This verification link is invalid or has expired.")
			return
		}
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true, "verified": true})
}

func (s *Server) handleResendVerification(w http.ResponseWriter, r *http.Request, p *principal) {
	if p.User.EmailVerifiedAt != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "already_verified": true})
		return
	}
	if err := s.sendVerificationEmail(r, p.User); err != nil {
		s.deps.Logger.Printf("auth: send verification email for user %d: %v", p.User.ID, err)
		writeError(w, http.StatusInternalServerError, "Unable to send verification email.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
