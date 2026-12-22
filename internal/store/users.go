package store

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"databasement/internal/cryptox"
	"databasement/internal/model"
)

// CountUsers returns the number of registered users.
func (s *Store) CountUsers() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n)
	return n, err
}

// CreateFirstUser atomically creates the default organization, the first
// (super admin) user and an admin membership for them.
func (s *Store) CreateFirstUser(name, email, passwordHash, organizationName string) (*model.User, *model.Organization, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()

	now := model.Now()
	org := &model.Organization{
		ID:        model.NewID(),
		Name:      organizationName,
		IsDefault: true,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if _, err := tx.Exec(`INSERT INTO organizations (id, name, is_default, created_at, updated_at) VALUES (?, ?, 1, ?, ?)`,
		org.ID, org.Name, now, now); err != nil {
		return nil, nil, fmt.Errorf("create organization: %w", err)
	}
	res, err := tx.Exec(`INSERT INTO users (name, email, password_hash, is_super_admin, email_verified_at, created_at, updated_at) VALUES (?, ?, ?, 1, ?, ?, ?)`,
		name, strings.TrimSpace(email), passwordHash, now, now, now)
	if err != nil {
		return nil, nil, fmt.Errorf("create user: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, nil, err
	}
	if _, err := tx.Exec(`INSERT INTO organization_user (organization_id, user_id, role) VALUES (?, ?, 'admin')`, org.ID, id); err != nil {
		return nil, nil, fmt.Errorf("create membership: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, nil, err
	}
	user := &model.User{
		ID:              id,
		Name:            name,
		Email:           strings.TrimSpace(email),
		PasswordHash:    passwordHash,
		IsSuperAdmin:    true,
		Locale:          "en",
		EmailVerifiedAt: now,
		CreatedAt:       now,
		UpdatedAt:       now,
		Role:            "admin",
	}
	return user, org, nil
}

// CreateOrganization creates an organization.
func (s *Store) CreateOrganization(name string, isDefault bool) (*model.Organization, error) {
	now := model.Now()
	org := &model.Organization{ID: model.NewID(), Name: name, IsDefault: isDefault, CreatedAt: now, UpdatedAt: now}
	_, err := s.db.Exec(`INSERT INTO organizations (id, name, is_default, created_at, updated_at) VALUES (?, ?, ?, ?, ?)`,
		org.ID, org.Name, boolInt(isDefault), now, now)
	if err != nil {
		return nil, err
	}
	return org, nil
}

// GetOrganization loads one organization.
func (s *Store) GetOrganization(id string) (*model.Organization, error) {
	o := &model.Organization{}
	var isDefault int
	err := s.db.QueryRow(`SELECT id, name, is_default, created_at, updated_at FROM organizations WHERE id = ?`, id).
		Scan(&o.ID, &o.Name, &isDefault, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	o.IsDefault = isDefault == 1
	return o, nil
}

// DefaultOrganization returns the organization flagged as default, falling
// back to the oldest organization.
func (s *Store) DefaultOrganization() (*model.Organization, error) {
	o := &model.Organization{}
	var isDefault int
	err := s.db.QueryRow(`SELECT id, name, is_default, created_at, updated_at FROM organizations ORDER BY is_default DESC, created_at ASC LIMIT 1`).
		Scan(&o.ID, &o.Name, &isDefault, &o.CreatedAt, &o.UpdatedAt)
	if err != nil {
		return nil, err
	}
	o.IsDefault = isDefault == 1
	return o, nil
}

// ListOrganizations lists every organization.
func (s *Store) ListOrganizations() ([]model.Organization, error) {
	rows, err := s.db.Query(`SELECT id, name, is_default, created_at, updated_at FROM organizations ORDER BY is_default DESC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Organization{}
	for rows.Next() {
		var o model.Organization
		var isDefault int
		if err := rows.Scan(&o.ID, &o.Name, &isDefault, &o.CreatedAt, &o.UpdatedAt); err != nil {
			return nil, err
		}
		o.IsDefault = isDefault == 1
		out = append(out, o)
	}
	return out, rows.Err()
}

// CreateUser inserts a user and adds them to an organization with role.
func (s *Store) CreateUser(name, email, passwordHash string, isSuperAdmin bool, orgID, role string) (*model.User, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := model.Now()
	res, err := tx.Exec(`INSERT INTO users (name, email, password_hash, is_super_admin, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		name, strings.TrimSpace(email), passwordHash, boolInt(isSuperAdmin), now, now)
	if err != nil {
		return nil, fmt.Errorf("create user: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(`INSERT INTO organization_user (organization_id, user_id, role) VALUES (?, ?, ?)`, orgID, id, role); err != nil {
		return nil, fmt.Errorf("create membership: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return &model.User{
		ID:           id,
		Name:         name,
		Email:        strings.TrimSpace(email),
		PasswordHash: passwordHash,
		IsSuperAdmin: isSuperAdmin,
		Locale:       "en",
		CreatedAt:    now,
		UpdatedAt:    now,
		Role:         role,
	}, nil
}

func scanUser(scan func(dest ...any) error) (*model.User, error) {
	u := &model.User{}
	var super int
	var verified sql.NullString
	var role sql.NullString
	if err := scan(&u.ID, &u.Name, &u.Email, &u.PasswordHash, &super, &u.Locale, &verified, &u.CreatedAt, &u.UpdatedAt, &role); err != nil {
		return nil, err
	}
	u.IsSuperAdmin = super == 1
	u.EmailVerifiedAt = verified.String
	u.Role = role.String
	return u, nil
}

// GetUserByID loads a user by id (without org role).
func (s *Store) GetUserByID(id int64) (*model.User, error) {
	row := s.db.QueryRow(`SELECT id, name, email, password_hash, is_super_admin, locale, email_verified_at, created_at, updated_at, NULL FROM users WHERE id = ?`, id)
	return scanUser(row.Scan)
}

// GetUserByEmail loads a user by email (case-insensitive).
func (s *Store) GetUserByEmail(email string) (*model.User, error) {
	row := s.db.QueryRow(`SELECT id, name, email, password_hash, is_super_admin, locale, email_verified_at, created_at, updated_at, NULL FROM users WHERE email = ?`, strings.TrimSpace(email))
	return scanUser(row.Scan)
}

// GetUserInOrg loads a user together with their role in an organization.
func (s *Store) GetUserInOrg(id int64, orgID string) (*model.User, error) {
	row := s.db.QueryRow(`SELECT u.id, u.name, u.email, u.password_hash, u.is_super_admin, u.locale, u.email_verified_at, u.created_at, u.updated_at, ou.role
		FROM users u JOIN organization_user ou ON ou.user_id = u.id
		WHERE u.id = ? AND ou.organization_id = ?`, id, orgID)
	return scanUser(row.Scan)
}

// ListUsers lists the users of an organization with their role.
func (s *Store) ListUsers(orgID string) ([]model.User, error) {
	rows, err := s.db.Query(`SELECT u.id, u.name, u.email, u.password_hash, u.is_super_admin, u.locale, u.email_verified_at, u.created_at, u.updated_at, ou.role
		FROM users u JOIN organization_user ou ON ou.user_id = u.id
		WHERE ou.organization_id = ? ORDER BY u.name ASC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.User{}
	for rows.Next() {
		u, err := scanUser(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, *u)
	}
	return out, rows.Err()
}

// UpdateUserFields updates the editable profile fields of a user. Changing the
// email address clears any previous email verification.
func (s *Store) UpdateUserFields(id int64, name, email string) error {
	email = strings.TrimSpace(email)
	_, err := s.db.Exec(`UPDATE users SET name = ?, email = ?,
		email_verified_at = CASE WHEN lower(email) = lower(?) THEN email_verified_at ELSE NULL END,
		updated_at = ? WHERE id = ?`, name, email, email, model.Now(), id)
	return err
}

// UpdateUserPassword sets a new password hash.
func (s *Store) UpdateUserPassword(id int64, hash string) error {
	_, err := s.db.Exec(`UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`, hash, model.Now(), id)
	return err
}

// SetSuperAdmin toggles the super admin flag.
func (s *Store) SetSuperAdmin(id int64, value bool) error {
	_, err := s.db.Exec(`UPDATE users SET is_super_admin = ?, updated_at = ? WHERE id = ?`, boolInt(value), model.Now(), id)
	return err
}

// UpdateMembershipRole changes a user's role in an organization.
func (s *Store) UpdateMembershipRole(orgID string, userID int64, role string) error {
	_, err := s.db.Exec(`UPDATE organization_user SET role = ? WHERE organization_id = ? AND user_id = ?`, role, orgID, userID)
	return err
}

// DeleteUser removes a user and their memberships/sessions.
func (s *Store) DeleteUser(id int64) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

// CountSuperAdmins counts remaining super admin accounts.
func (s *Store) CountSuperAdmins() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE is_super_admin = 1`).Scan(&n)
	return n, err
}

// ListMembershipsForUser returns the organizations a user belongs to.
func (s *Store) ListMembershipsForUser(userID int64) ([]model.Membership, error) {
	rows, err := s.db.Query(`SELECT ou.organization_id, o.name, ou.role
		FROM organization_user ou JOIN organizations o ON o.id = ou.organization_id
		WHERE ou.user_id = ? ORDER BY o.is_default DESC, o.name ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Membership{}
	for rows.Next() {
		var m model.Membership
		if err := rows.Scan(&m.OrganizationID, &m.OrganizationName, &m.Role); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// DefaultOrgForUser returns the organization id of the user's default (or
// first) membership.
func (s *Store) DefaultOrgForUser(userID int64) (string, error) {
	var orgID string
	err := s.db.QueryRow(`SELECT ou.organization_id
		FROM organization_user ou JOIN organizations o ON o.id = ou.organization_id
		WHERE ou.user_id = ? ORDER BY o.is_default DESC, o.created_at ASC LIMIT 1`, userID).Scan(&orgID)
	return orgID, err
}

// CreateSession stores a new login session.
func (s *Store) CreateSession(tokenHash string, userID int64, orgID string, expiresAt string) error {
	_, err := s.db.Exec(`INSERT INTO sessions (token_hash, user_id, organization_id, expires_at, created_at) VALUES (?, ?, ?, ?, ?)`,
		tokenHash, userID, orgID, expiresAt, model.Now())
	return err
}

// GetSession resolves a session token hash to its user and organization.
func (s *Store) GetSession(tokenHash string) (userID int64, orgID sql.NullString, expiresAt string, err error) {
	err = s.db.QueryRow(`SELECT user_id, organization_id, expires_at FROM sessions WHERE token_hash = ?`, tokenHash).
		Scan(&userID, &orgID, &expiresAt)
	return
}

// UpdateSessionOrganization switches the active organization of a session.
func (s *Store) UpdateSessionOrganization(tokenHash, orgID string) error {
	_, err := s.db.Exec(`UPDATE sessions SET organization_id = ? WHERE token_hash = ?`, orgID, tokenHash)
	return err
}

// DeleteSession removes a session by token hash.
func (s *Store) DeleteSession(tokenHash string) error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE token_hash = ?`, tokenHash)
	return err
}

// DeleteExpiredSessions prunes expired sessions.
func (s *Store) DeleteExpiredSessions() error {
	_, err := s.db.Exec(`DELETE FROM sessions WHERE expires_at < ?`, model.Now())
	return err
}

// CreateAPIToken stores a personal API token (hash only).
func (s *Store) CreateAPIToken(userID int64, orgID, name, tokenHash string) (string, error) {
	id := model.NewID()
	_, err := s.db.Exec(`INSERT INTO api_tokens (id, user_id, organization_id, name, token_hash, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, userID, orgID, name, tokenHash, model.Now())
	return id, err
}

// FindAPIToken resolves a token hash to its user/org and touches last_used_at.
func (s *Store) FindAPIToken(tokenHash string) (userID int64, orgID sql.NullString, err error) {
	err = s.db.QueryRow(`SELECT user_id, organization_id FROM api_tokens WHERE token_hash = ?`, tokenHash).Scan(&userID, &orgID)
	if err == nil {
		_, _ = s.db.Exec(`UPDATE api_tokens SET last_used_at = ? WHERE token_hash = ?`, model.Now(), tokenHash)
	}
	return
}

// APIToken is the safe view of a personal API token (never the hash).
type APIToken struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	LastUsedAt *string `json:"last_used_at"`
	CreatedAt  string  `json:"created_at"`
}

// ListAPITokens lists a user's personal API tokens.
func (s *Store) ListAPITokens(userID int64) ([]APIToken, error) {
	rows, err := s.db.Query(`SELECT id, name, last_used_at, created_at FROM api_tokens WHERE user_id = ? ORDER BY created_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []APIToken{}
	for rows.Next() {
		var t APIToken
		var last sql.NullString
		if err := rows.Scan(&t.ID, &t.Name, &last, &t.CreatedAt); err != nil {
			return nil, err
		}
		if last.Valid {
			v := last.String
			t.LastUsedAt = &v
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteAPIToken removes one of a user's tokens.
func (s *Store) DeleteAPIToken(userID int64, id string) error {
	res, err := s.db.Exec(`DELETE FROM api_tokens WHERE id = ? AND user_id = ?`, id, userID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ErrNotFound is returned when a lookup finds no row.
var ErrNotFound = sql.ErrNoRows

// IsNotFound reports whether err is sql.ErrNoRows.
func IsNotFound(err error) bool {
	return errors.Is(err, sql.ErrNoRows)
}

// CreateSessionToken is a convenience wrapper hashing the raw token.
func (s *Store) CreateSessionToken(rawToken string, userID int64, orgID string, ttl time.Duration) error {
	expires := time.Now().UTC().Add(ttl).Format(model.TimeFormat)
	return s.CreateSession(cryptox.HashToken(rawToken), userID, orgID, expires)
}
