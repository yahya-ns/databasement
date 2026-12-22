package store

import (
	"crypto/subtle"
	"database/sql"
	"errors"
	"time"

	"databasement/internal/model"
)

// ErrInvalidToken is returned when a password reset or email verification token
// does not exist, was already used, or has expired.
var ErrInvalidToken = errors.New("invalid or expired token")

func tokenExpired(expiresAt string) bool {
	exp := model.ParseTime(expiresAt)
	return !exp.IsZero() && !exp.After(time.Now().UTC())
}

// CreatePasswordResetToken stores one reset token per email, replacing any
// previous request for the same address.
func (s *Store) CreatePasswordResetToken(email, tokenHash string, expiresAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM password_reset_tokens WHERE email = ?`, email); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO password_reset_tokens (email, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		email, tokenHash, expiresAt.UTC().Format(model.TimeFormat), model.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// ResetPasswordWithToken atomically validates a one-time reset token, updates
// the user's password, removes the token and invalidates existing sessions.
func (s *Store) ResetPasswordWithToken(email, tokenHash, passwordHash string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var storedHash, expiresAt string
	err = tx.QueryRow(`SELECT token_hash, expires_at FROM password_reset_tokens WHERE email = ?`, email).Scan(&storedHash, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrInvalidToken
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(storedHash), []byte(tokenHash)) != 1 || tokenExpired(expiresAt) {
		if tokenExpired(expiresAt) {
			if _, err := tx.Exec(`DELETE FROM password_reset_tokens WHERE email = ?`, email); err != nil {
				return err
			}
			if err := tx.Commit(); err != nil {
				return err
			}
		}
		return ErrInvalidToken
	}
	now := model.Now()
	res, err := tx.Exec(`UPDATE users SET password_hash = ?, updated_at = ? WHERE email = ?`, passwordHash, now, email)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrInvalidToken
	}
	if _, err := tx.Exec(`DELETE FROM password_reset_tokens WHERE email = ?`, email); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE email = ?)`, email); err != nil {
		return err
	}
	return tx.Commit()
}

// CreateEmailVerificationToken stores one verification token per user,
// replacing any token issued earlier.
func (s *Store) CreateEmailVerificationToken(userID int64, tokenHash string, expiresAt time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM email_verification_tokens WHERE user_id = ?`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO email_verification_tokens (user_id, token_hash, expires_at, created_at) VALUES (?, ?, ?, ?)`,
		userID, tokenHash, expiresAt.UTC().Format(model.TimeFormat), model.Now()); err != nil {
		return err
	}
	return tx.Commit()
}

// VerifyEmailToken consumes a one-time verification token and marks the user's
// email address as verified.
func (s *Store) VerifyEmailToken(tokenHash string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var userID int64
	var expiresAt string
	err = tx.QueryRow(`SELECT user_id, expires_at FROM email_verification_tokens WHERE token_hash = ?`, tokenHash).
		Scan(&userID, &expiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrInvalidToken
	}
	if err != nil {
		return 0, err
	}
	if tokenExpired(expiresAt) {
		if _, err := tx.Exec(`DELETE FROM email_verification_tokens WHERE token_hash = ?`, tokenHash); err != nil {
			return 0, err
		}
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 0, ErrInvalidToken
	}
	now := model.Now()
	if _, err := tx.Exec(`UPDATE users SET email_verified_at = COALESCE(email_verified_at, ?), updated_at = ? WHERE id = ?`, now, now, userID); err != nil {
		return 0, err
	}
	if _, err := tx.Exec(`DELETE FROM email_verification_tokens WHERE user_id = ?`, userID); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return userID, nil
}
