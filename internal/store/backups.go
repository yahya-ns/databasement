package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"databasement/internal/model"
)

const backupColumns = `b.id, b.organization_id, b.database_server_id, b.backup_schedule_id, b.path,
	b.retention_policy, b.retention_days, b.gfs_keep_daily, b.gfs_keep_weekly, b.gfs_keep_monthly,
	b.database_selection_mode, b.database_names, b.database_include_pattern, b.excluded_tables,
	b.compression_type, b.compression_level, b.created_at, b.updated_at`

func decodeJSONStrings(raw string) []string {
	out := []string{}
	if raw == "" {
		return out
	}
	_ = json.Unmarshal([]byte(raw), &out)
	if out == nil {
		out = []string{}
	}
	return out
}

func encodeJSONStrings(values []string) string {
	if values == nil {
		values = []string{}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func scanBackup(row rowScanner) (*model.Backup, error) {
	b := &model.Backup{}
	var scheduleID sql.NullString
	var names, excluded string
	if err := row.Scan(&b.ID, &b.OrganizationID, &b.DatabaseServerID, &scheduleID, &b.Path,
		&b.RetentionPolicy, &b.RetentionDays, &b.GfsKeepDaily, &b.GfsKeepWeekly, &b.GfsKeepMonthly,
		&b.DatabaseSelectionMode, &names, &b.DatabaseIncludePattern, &excluded,
		&b.CompressionType, &b.CompressionLevel, &b.CreatedAt, &b.UpdatedAt); err != nil {
		return nil, err
	}
	if scheduleID.Valid {
		b.BackupScheduleID = &scheduleID.String
	}
	b.DatabaseNames = decodeJSONStrings(names)
	b.ExcludedTables = decodeJSONStrings(excluded)
	b.Volumes = []model.Volume{}
	return b, nil
}

func normalizeBackup(b *model.Backup) {
	if b.RetentionPolicy == "" {
		b.RetentionPolicy = "days"
	}
	if b.RetentionDays <= 0 && b.RetentionPolicy == "days" {
		b.RetentionDays = 30
	}
	if b.DatabaseSelectionMode == "" {
		b.DatabaseSelectionMode = "all"
	}
	if b.CompressionType == "" {
		b.CompressionType = "gzip"
	}
	if b.CompressionLevel <= 0 {
		b.CompressionLevel = 6
	}
	if b.DatabaseNames == nil {
		b.DatabaseNames = []string{}
	}
	if b.ExcludedTables == nil {
		b.ExcludedTables = []string{}
	}
}

func insertBackupTx(tx *sql.Tx, b *model.Backup, serverID, orgID string, volumeIDs []string) error {
	normalizeBackup(b)
	now := model.Now()
	b.ID = model.NewID()
	b.DatabaseServerID = serverID
	b.OrganizationID = orgID
	b.CreatedAt, b.UpdatedAt = now, now
	_, err := tx.Exec(`INSERT INTO backups (id, organization_id, database_server_id, backup_schedule_id, path,
		retention_policy, retention_days, gfs_keep_daily, gfs_keep_weekly, gfs_keep_monthly,
		database_selection_mode, database_names, database_include_pattern, excluded_tables,
		compression_type, compression_level, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		b.ID, b.OrganizationID, b.DatabaseServerID, b.BackupScheduleID, b.Path,
		b.RetentionPolicy, b.RetentionDays, b.GfsKeepDaily, b.GfsKeepWeekly, b.GfsKeepMonthly,
		b.DatabaseSelectionMode, encodeJSONStrings(b.DatabaseNames), b.DatabaseIncludePattern, encodeJSONStrings(b.ExcludedTables),
		b.CompressionType, b.CompressionLevel, now, now)
	if err != nil {
		return fmt.Errorf("insert backup: %w", err)
	}
	if err := replaceBackupVolumesTx(tx, b.ID, volumeIDs); err != nil {
		return err
	}
	return nil
}

func updateBackupTx(tx *sql.Tx, b *model.Backup, volumeIDs []string) error {
	normalizeBackup(b)
	now := model.Now()
	res, err := tx.Exec(`UPDATE backups SET backup_schedule_id = ?, path = ?, retention_policy = ?, retention_days = ?,
		gfs_keep_daily = ?, gfs_keep_weekly = ?, gfs_keep_monthly = ?, database_selection_mode = ?,
		database_names = ?, database_include_pattern = ?, excluded_tables = ?, compression_type = ?,
		compression_level = ?, updated_at = ? WHERE id = ? AND organization_id = ?`,
		b.BackupScheduleID, b.Path, b.RetentionPolicy, b.RetentionDays,
		b.GfsKeepDaily, b.GfsKeepWeekly, b.GfsKeepMonthly, b.DatabaseSelectionMode,
		encodeJSONStrings(b.DatabaseNames), b.DatabaseIncludePattern, encodeJSONStrings(b.ExcludedTables),
		b.CompressionType, b.CompressionLevel, now, b.ID, b.OrganizationID)
	if err != nil {
		return fmt.Errorf("update backup: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	b.UpdatedAt = now
	if err := replaceBackupVolumesTx(tx, b.ID, volumeIDs); err != nil {
		return err
	}
	return nil
}

func replaceBackupVolumesTx(tx *sql.Tx, backupID string, volumeIDs []string) error {
	if _, err := tx.Exec(`DELETE FROM backup_volumes WHERE backup_id = ?`, backupID); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, volumeID := range volumeIDs {
		if volumeID == "" || seen[volumeID] {
			continue
		}
		seen[volumeID] = true
		if _, err := tx.Exec(`INSERT INTO backup_volumes (backup_id, volume_id) VALUES (?, ?)`, backupID, volumeID); err != nil {
			return fmt.Errorf("attach volume: %w", err)
		}
	}
	return nil
}

// UpdateBackup saves a backup configuration and its attached volumes.
func (s *Store) UpdateBackup(b *model.Backup, volumeIDs []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := updateBackupTx(tx, b, volumeIDs); err != nil {
		return err
	}
	return tx.Commit()
}

// loadBackupRelations fills in schedule and volume relations.
func (s *Store) loadBackupRelations(b *model.Backup) error {
	if b.BackupScheduleID != nil {
		sched, err := s.findScheduleByID(*b.BackupScheduleID)
		if err == nil {
			b.Schedule = sched
		} else if !IsNotFound(err) {
			return err
		}
	}
	rows, err := s.db.Query(`SELECT v.id, v.organization_id, v.name, v.type, v.config, v.created_at, v.updated_at
		FROM volumes v JOIN backup_volumes bv ON bv.volume_id = v.id
		WHERE bv.backup_id = ? ORDER BY v.name ASC`, b.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	b.Volumes = []model.Volume{}
	for rows.Next() {
		v, err := s.scanVolume(rows)
		if err != nil {
			return err
		}
		b.Volumes = append(b.Volumes, *v)
	}
	return rows.Err()
}

// GetBackup loads a backup configuration with schedule and volumes, scoped to
// an organization.
func (s *Store) GetBackup(orgID, id string) (*model.Backup, error) {
	b, err := scanBackup(s.db.QueryRow(`SELECT `+backupColumns+` FROM backups b WHERE b.id = ? AND b.organization_id = ?`, id, orgID))
	if err != nil {
		return nil, err
	}
	if err := s.loadBackupRelations(b); err != nil {
		return nil, err
	}
	return b, nil
}

// FindBackup loads a backup by id without organization scoping.
func (s *Store) FindBackup(id string) (*model.Backup, error) {
	b, err := scanBackup(s.db.QueryRow(`SELECT `+backupColumns+` FROM backups b WHERE b.id = ?`, id))
	if err != nil {
		return nil, err
	}
	if err := s.loadBackupRelations(b); err != nil {
		return nil, err
	}
	return b, nil
}

// PrimaryBackup returns the first (and normally only) backup configuration of
// a database server.
func (s *Store) PrimaryBackup(serverID string) (*model.Backup, error) {
	b, err := scanBackup(s.db.QueryRow(`SELECT `+backupColumns+` FROM backups b
		WHERE b.database_server_id = ? ORDER BY b.created_at ASC LIMIT 1`, serverID))
	if err != nil {
		return nil, err
	}
	if err := s.loadBackupRelations(b); err != nil {
		return nil, err
	}
	return b, nil
}

// ListBackupsWithRetention returns every backup configuration whose retention
// policy deletes expired snapshots (days or gfs), across organizations.
func (s *Store) ListBackupsWithRetention() ([]model.Backup, error) {
	rows, err := s.db.Query(`SELECT ` + backupColumns + ` FROM backups b
		WHERE b.retention_policy IN ('days', 'gfs') ORDER BY b.created_at ASC`)
	if err != nil {
		return nil, err
	}
	var out []model.Backup
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListBackupsForOrganization returns every backup configuration of an
// organization, across all retention policies, oldest first.
func (s *Store) ListBackupsForOrganization(orgID string) ([]model.Backup, error) {
	rows, err := s.db.Query(`SELECT `+backupColumns+` FROM backups b WHERE b.organization_id = ? ORDER BY b.created_at ASC, b.id ASC`, orgID)
	if err != nil {
		return nil, err
	}
	var out []model.Backup
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.loadBackupRelations(&out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// BackupsBySchedule lists every backup configuration using a schedule.
func (s *Store) BackupsBySchedule(scheduleID string) ([]model.Backup, error) {
	rows, err := s.db.Query(`SELECT `+backupColumns+` FROM backups b WHERE b.backup_schedule_id = ? ORDER BY b.created_at ASC`, scheduleID)
	if err != nil {
		return nil, err
	}
	var out []model.Backup
	for rows.Next() {
		b, err := scanBackup(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *b)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.loadBackupRelations(&out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ---- Schedules ----

const scheduleColumns = `sc.id, sc.organization_id, sc.name, sc.expression, sc.last_checked_at, sc.created_at, sc.updated_at,
	(SELECT COUNT(*) FROM backups b WHERE b.backup_schedule_id = sc.id)`

func scanSchedule(row rowScanner) (*model.Schedule, error) {
	sc := &model.Schedule{}
	var lastChecked sql.NullString
	if err := row.Scan(&sc.ID, &sc.OrganizationID, &sc.Name, &sc.Expression, &lastChecked, &sc.CreatedAt, &sc.UpdatedAt, &sc.BackupCount); err != nil {
		return nil, err
	}
	if lastChecked.Valid {
		sc.LastCheckedAt = &lastChecked.String
	}
	return sc, nil
}

// ListSchedules lists the schedules of an organization.
func (s *Store) ListSchedules(orgID string) ([]model.Schedule, error) {
	rows, err := s.db.Query(`SELECT `+scheduleColumns+` FROM backup_schedules sc WHERE sc.organization_id = ? ORDER BY sc.name ASC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Schedule{}
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sc)
	}
	return out, rows.Err()
}

// GetSchedule loads a schedule scoped to an organization.
func (s *Store) GetSchedule(orgID, id string) (*model.Schedule, error) {
	return scanSchedule(s.db.QueryRow(`SELECT `+scheduleColumns+` FROM backup_schedules sc WHERE sc.id = ? AND sc.organization_id = ?`, id, orgID))
}

func (s *Store) findScheduleByID(id string) (*model.Schedule, error) {
	return scanSchedule(s.db.QueryRow(`SELECT `+scheduleColumns+` FROM backup_schedules sc WHERE sc.id = ?`, id))
}

// ListAllSchedules lists every schedule across organizations (scheduler use).
func (s *Store) ListAllSchedules() ([]model.Schedule, error) {
	rows, err := s.db.Query(`SELECT ` + scheduleColumns + ` FROM backup_schedules sc ORDER BY sc.created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Schedule{}
	for rows.Next() {
		sc, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *sc)
	}
	return out, rows.Err()
}

// CreateSchedule inserts a schedule.
func (s *Store) CreateSchedule(sc *model.Schedule) error {
	now := model.Now()
	sc.ID = model.NewID()
	sc.CreatedAt, sc.UpdatedAt = now, now
	sc.LastCheckedAt = &now
	_, err := s.db.Exec(`INSERT INTO backup_schedules (id, organization_id, name, expression, last_checked_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`, sc.ID, sc.OrganizationID, sc.Name, sc.Expression, sc.LastCheckedAt, now, now)
	return err
}

// UpdateSchedule updates a schedule's name and expression.
func (s *Store) UpdateSchedule(sc *model.Schedule) error {
	now := model.Now()
	res, err := s.db.Exec(`UPDATE backup_schedules SET name = ?, expression = ?, updated_at = ? WHERE id = ? AND organization_id = ?`,
		sc.Name, sc.Expression, now, sc.ID, sc.OrganizationID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	sc.UpdatedAt = now
	return nil
}

// DeleteSchedule deletes a schedule; backups referencing it keep working
// without a schedule.
func (s *Store) DeleteSchedule(orgID, id string) error {
	res, err := s.db.Exec(`DELETE FROM backup_schedules WHERE id = ? AND organization_id = ?`, id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// TouchScheduleChecked stores the scheduler watermark for a schedule.
func (s *Store) TouchScheduleChecked(id, at string) error {
	_, err := s.db.Exec(`UPDATE backup_schedules SET last_checked_at = ? WHERE id = ?`, at, id)
	return err
}
