package store

import (
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"

	"databasement/internal/model"
)

// Role domain errors.
var (
	ErrRoleBuiltIn = errors.New("cannot delete a built-in role")
	ErrRoleInUse   = errors.New("role is still assigned to users")
)

const roleColumns = `r.id, r.name, r.label, r.built_in, r.created_at, r.updated_at,
	(SELECT COUNT(*) FROM organization_user ou WHERE ou.role = r.name)`

func scanRole(scan func(dest ...any) error) (*model.Role, error) {
	r := &model.Role{}
	var builtIn int
	if err := scan(&r.ID, &r.Name, &r.Label, &builtIn, &r.CreatedAt, &r.UpdatedAt, &r.MemberCount); err != nil {
		return nil, err
	}
	r.BuiltIn = builtIn == 1
	r.Abilities = []string{}
	return r, nil
}

func cleanAbilities(abilities []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, ability := range abilities {
		ability = strings.TrimSpace(ability)
		if ability == "" || seen[ability] || !model.ValidAbility(ability) {
			continue
		}
		seen[ability] = true
		out = append(out, ability)
	}
	sort.Strings(out)
	return out
}

func roleSlug(label string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(label) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		return "role"
	}
	return slug
}

// ListRoles returns every role with its granted abilities and member count.
func (s *Store) ListRoles() ([]model.Role, error) {
	rows, err := s.db.Query(`SELECT ` + roleColumns + `
		FROM roles r
		ORDER BY r.built_in DESC,
			CASE r.name WHEN 'admin' THEN 1 WHEN 'member' THEN 2 WHEN 'operator' THEN 3 WHEN 'viewer' THEN 4 ELSE 5 END,
			r.label COLLATE NOCASE ASC, r.id ASC`)
	if err != nil {
		return nil, err
	}
	roles := []model.Role{}
	byID := map[int64]int{}
	for rows.Next() {
		r, err := scanRole(rows.Scan)
		if err != nil {
			rows.Close()
			return nil, err
		}
		byID[r.ID] = len(roles)
		roles = append(roles, *r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	abilityRows, err := s.db.Query(`SELECT role_id, ability FROM role_abilities ORDER BY ability ASC`)
	if err != nil {
		return nil, err
	}
	defer abilityRows.Close()
	for abilityRows.Next() {
		var roleID int64
		var ability string
		if err := abilityRows.Scan(&roleID, &ability); err != nil {
			return nil, err
		}
		if idx, ok := byID[roleID]; ok {
			roles[idx].Abilities = append(roles[idx].Abilities, ability)
		}
	}
	return roles, abilityRows.Err()
}

// GetRole loads one role with its abilities.
func (s *Store) GetRole(id int64) (*model.Role, error) {
	r, err := scanRole(s.db.QueryRow(`SELECT `+roleColumns+` FROM roles r WHERE r.id = ?`, id).Scan)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT ability FROM role_abilities WHERE role_id = ? ORDER BY ability ASC`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var ability string
		if err := rows.Scan(&ability); err != nil {
			return nil, err
		}
		r.Abilities = append(r.Abilities, ability)
	}
	return r, rows.Err()
}

// RoleExists reports whether a role with the given name exists.
func (s *Store) RoleExists(name string) (bool, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM roles WHERE name = ?`, name).Scan(&n); err != nil {
		return false, err
	}
	return n > 0, nil
}

func insertRoleAbilities(tx *sql.Tx, roleID int64, abilities []string) error {
	for _, ability := range cleanAbilities(abilities) {
		if _, err := tx.Exec(`INSERT INTO role_abilities (role_id, ability) VALUES (?, ?)`, roleID, ability); err != nil {
			return err
		}
	}
	return nil
}

// CreateRole creates a custom role with a unique slug name derived from label.
func (s *Store) CreateRole(label string, abilities []string) (*model.Role, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	rows, err := tx.Query(`SELECT name FROM roles`)
	if err != nil {
		return nil, err
	}
	existing := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return nil, err
		}
		existing[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()

	base := roleSlug(label)
	name := base
	for suffix := 2; existing[name]; suffix++ {
		name = fmt.Sprintf("%s-%d", base, suffix)
	}
	now := model.Now()
	res, err := tx.Exec(`INSERT INTO roles (name, label, built_in, created_at, updated_at) VALUES (?, ?, 0, ?, ?)`,
		name, strings.TrimSpace(label), now, now)
	if err != nil {
		return nil, fmt.Errorf("create role: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := insertRoleAbilities(tx, id, abilities); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.GetRole(id)
}

// UpdateRole changes a role's label and replaces its granted abilities.
func (s *Store) UpdateRole(id int64, label string, abilities []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	res, err := tx.Exec(`UPDATE roles SET label = ?, updated_at = ? WHERE id = ?`, strings.TrimSpace(label), model.Now(), id)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	if _, err := tx.Exec(`DELETE FROM role_abilities WHERE role_id = ?`, id); err != nil {
		return err
	}
	if err := insertRoleAbilities(tx, id, abilities); err != nil {
		return err
	}
	return tx.Commit()
}

// DeleteRole removes a custom role that no organization member holds.
func (s *Store) DeleteRole(id int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var name string
	var builtIn int
	if err := tx.QueryRow(`SELECT name, built_in FROM roles WHERE id = ?`, id).Scan(&name, &builtIn); err != nil {
		return err
	}
	if builtIn == 1 {
		return ErrRoleBuiltIn
	}
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM organization_user WHERE role = ?`, name).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return ErrRoleInUse
	}
	if _, err := tx.Exec(`DELETE FROM roles WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// SetUserAbilities replaces the direct abilities of a user in an organization.
func (s *Store) SetUserAbilities(orgID string, userID int64, abilities []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM user_abilities WHERE user_id = ? AND organization_id = ?`, userID, orgID); err != nil {
		return err
	}
	for _, ability := range cleanAbilities(abilities) {
		if _, err := tx.Exec(`INSERT INTO user_abilities (user_id, organization_id, ability) VALUES (?, ?, ?)`, userID, orgID, ability); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// DirectAbilities returns the abilities granted directly to a user in an org.
func (s *Store) DirectAbilities(orgID string, userID int64) ([]string, error) {
	rows, err := s.db.Query(`SELECT ability FROM user_abilities WHERE user_id = ? AND organization_id = ? ORDER BY ability ASC`, userID, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var ability string
		if err := rows.Scan(&ability); err != nil {
			return nil, err
		}
		if model.ValidAbility(ability) {
			out = append(out, ability)
		}
	}
	return out, rows.Err()
}

// EffectiveAbilities resolves the abilities of a user in an organization:
// all catalogue abilities for super admins, otherwise role abilities plus
// direct user abilities. Unknown abilities left in storage are ignored.
func (s *Store) EffectiveAbilities(orgID string, userID int64, role string, superAdmin bool) ([]string, error) {
	if superAdmin {
		return model.AllAbilityNames(), nil
	}
	rows, err := s.db.Query(`SELECT ability FROM role_abilities ra JOIN roles r ON r.id = ra.role_id WHERE r.name = ?
		UNION
		SELECT ability FROM user_abilities WHERE user_id = ? AND organization_id = ?
		ORDER BY 1`, role, userID, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var ability string
		if err := rows.Scan(&ability); err != nil {
			return nil, err
		}
		if model.ValidAbility(ability) {
			out = append(out, ability)
		}
	}
	return out, rows.Err()
}
