package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"databasement/internal/model"
)

// ErrEmailTaken is returned when an invitation targets an existing account.
var ErrEmailTaken = errors.New("email already taken")

// ErrInvitationPending is returned when a pending invitation already exists
// for the same email address.
var ErrInvitationPending = errors.New("an invitation for this email is already pending")

const invitationColumns = `id, organization_id, name, email, role, is_super_admin, token_hash, expires_at, accepted_at, invited_by_user_id, created_at, updated_at, abilities`

func scanInvitation(scan func(dest ...any) error) (*model.Invitation, error) {
	inv := &model.Invitation{}
	var super int
	var accepted sql.NullString
	var invitedBy sql.NullInt64
	var rawAbilities string
	if err := scan(&inv.ID, &inv.OrganizationID, &inv.Name, &inv.Email, &inv.Role, &super,
		&inv.TokenHash, &inv.ExpiresAt, &accepted, &invitedBy, &inv.CreatedAt, &inv.UpdatedAt, &rawAbilities); err != nil {
		return nil, err
	}
	inv.IsSuperAdmin = super == 1
	inv.AcceptedAt = accepted.String
	if invitedBy.Valid {
		id := invitedBy.Int64
		inv.InvitedByUserID = &id
	}
	if rawAbilities != "" && json.Unmarshal([]byte(rawAbilities), &inv.Abilities) != nil {
		inv.Abilities = nil
	}
	if inv.Abilities == nil {
		inv.Abilities = []string{}
	}
	return inv, nil
}

// CreateInvitation stores a pending invitation for an email that has no
// account yet and no other pending invitation.
func (s *Store) CreateInvitation(orgID, name, email, role string, abilities []string, isSuperAdmin bool, tokenHash string, expiresAt time.Time, invitedByUserID int64) (*model.Invitation, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	email = strings.TrimSpace(email)
	now := model.Now()
	var existing int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE email = ?`, email).Scan(&existing); err != nil {
		return nil, err
	}
	if existing > 0 {
		return nil, ErrEmailTaken
	}
	if _, err := tx.Exec(`DELETE FROM invitations WHERE email = ? AND accepted_at IS NULL AND expires_at <= ?`, email, now); err != nil {
		return nil, err
	}
	var pending int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM invitations WHERE email = ? AND accepted_at IS NULL`, email).Scan(&pending); err != nil {
		return nil, err
	}
	if pending > 0 {
		return nil, ErrInvitationPending
	}
	inv := &model.Invitation{
		ID:              model.NewID(),
		OrganizationID:  orgID,
		Name:            name,
		Email:           email,
		Role:            role,
		IsSuperAdmin:    isSuperAdmin,
		TokenHash:       tokenHash,
		ExpiresAt:       expiresAt.UTC().Format(model.TimeFormat),
		InvitedByUserID: &invitedByUserID,
		CreatedAt:       now,
		UpdatedAt:       now,
		Status:          "pending",
	}
	abilities = cleanAbilities(abilities)
	if abilities == nil {
		abilities = []string{}
	}
	rawAbilities, err := json.Marshal(abilities)
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO invitations (id, organization_id, name, email, role, is_super_admin, token_hash, expires_at, invited_by_user_id, created_at, updated_at, abilities)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		inv.ID, inv.OrganizationID, inv.Name, inv.Email, inv.Role, boolInt(inv.IsSuperAdmin),
		inv.TokenHash, inv.ExpiresAt, invitedByUserID, now, now, string(rawAbilities)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return inv, nil
}

// ListInvitations returns every invitation of an organization, newest first.
func (s *Store) ListInvitations(orgID string) ([]model.Invitation, error) {
	rows, err := s.db.Query(`SELECT `+invitationColumns+` FROM invitations WHERE organization_id = ? ORDER BY created_at DESC, id DESC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Invitation{}
	for rows.Next() {
		inv, err := scanInvitation(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *inv)
	}
	return out, rows.Err()
}

// GetInvitationByTokenHash loads a pending (not accepted) invitation by token.
func (s *Store) GetInvitationByTokenHash(tokenHash string) (*model.Invitation, error) {
	row := s.db.QueryRow(`SELECT `+invitationColumns+` FROM invitations WHERE token_hash = ? AND accepted_at IS NULL`, tokenHash)
	return scanInvitation(row.Scan)
}

// ResendInvitation rotates the token and expiry of a pending invitation.
func (s *Store) ResendInvitation(orgID, id, tokenHash string, expiresAt time.Time) (*model.Invitation, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := model.Now()
	res, err := tx.Exec(`UPDATE invitations SET token_hash = ?, expires_at = ?, updated_at = ? WHERE id = ? AND organization_id = ? AND accepted_at IS NULL`,
		tokenHash, expiresAt.UTC().Format(model.TimeFormat), now, id, orgID)
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, sql.ErrNoRows
	}
	inv, err := scanInvitation(tx.QueryRow(`SELECT `+invitationColumns+` FROM invitations WHERE id = ?`, id).Scan)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return inv, nil
}

// DeleteInvitation cancels a pending invitation.
func (s *Store) DeleteInvitation(orgID, id string) error {
	res, err := s.db.Exec(`DELETE FROM invitations WHERE id = ? AND organization_id = ? AND accepted_at IS NULL`, id, orgID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// AcceptInvitation consumes a pending invitation, creates the account with
// the invited role and membership, and returns both records.
func (s *Store) AcceptInvitation(tokenHash, passwordHash string) (*model.Invitation, *model.User, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	inv, err := scanInvitation(tx.QueryRow(`SELECT `+invitationColumns+` FROM invitations WHERE token_hash = ? AND accepted_at IS NULL`, tokenHash).Scan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrInvalidToken
	}
	if err != nil {
		return nil, nil, err
	}
	if tokenExpired(inv.ExpiresAt) {
		return nil, nil, ErrInvalidToken
	}
	var existing int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE email = ?`, inv.Email).Scan(&existing); err != nil {
		return nil, nil, err
	}
	if existing > 0 {
		return nil, nil, ErrEmailTaken
	}
	now := model.Now()
	res, err := tx.Exec(`INSERT INTO users (name, email, password_hash, is_super_admin, locale, email_verified_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, 'en', ?, ?, ?)`,
		inv.Name, inv.Email, passwordHash, boolInt(inv.IsSuperAdmin), now, now, now)
	if err != nil {
		return nil, nil, err
	}
	userID, err := res.LastInsertId()
	if err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(`INSERT INTO organization_user (organization_id, user_id, role) VALUES (?, ?, ?)`, inv.OrganizationID, userID, inv.Role); err != nil {
		return nil, nil, err
	}
	for _, ability := range cleanAbilities(inv.Abilities) {
		if _, err := tx.Exec(`INSERT INTO user_abilities (user_id, organization_id, ability) VALUES (?, ?, ?)`, userID, inv.OrganizationID, ability); err != nil {
			return nil, nil, err
		}
	}
	if _, err := tx.Exec(`UPDATE invitations SET accepted_at = ?, updated_at = ? WHERE id = ?`, now, now, inv.ID); err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	inv.AcceptedAt = now
	inv.UpdatedAt = now
	inv.Status = "accepted"
	user := &model.User{
		ID:              userID,
		Name:            inv.Name,
		Email:           inv.Email,
		PasswordHash:    passwordHash,
		IsSuperAdmin:    inv.IsSuperAdmin,
		Locale:          "en",
		EmailVerifiedAt: now,
		CreatedAt:       now,
		UpdatedAt:       now,
		Role:            inv.Role,
	}
	return inv, user, nil
}
