package store

import (
	"database/sql"
	"encoding/json"
	"strings"

	"databasement/internal/model"
)

const restoreSelect = `SELECT r.id, r.organization_id, r.backup_job_id, r.snapshot_id, r.target_server_id,
	r.target_database, r.options, r.triggered_by_user_id, r.created_at, r.updated_at,
	COALESCE(j.status, 'pending'), COALESCE(j.duration_ms, 0), COALESCE(j.error_message, ''), j.started_at, j.completed_at,
	COALESCE(snap.database_name, ''), COALESCE(snap.database_type, ''), COALESCE(snap.filename, ''),
	COALESCE(ds.name, ''), COALESCE(u.name, '')
	FROM restores r
	LEFT JOIN backup_jobs j ON j.id = r.backup_job_id
	LEFT JOIN snapshots snap ON snap.id = r.snapshot_id
	LEFT JOIN database_servers ds ON ds.id = r.target_server_id
	LEFT JOIN users u ON u.id = r.triggered_by_user_id`

func scanRestore(row rowScanner) (*model.Restore, error) {
	r := &model.Restore{}
	var jobID, snapshotID, targetServerID sql.NullString
	var triggeredBy sql.NullInt64
	var startedAt, completedAt sql.NullString
	var options string
	if err := row.Scan(&r.ID, &r.OrganizationID, &jobID, &snapshotID, &targetServerID, &r.TargetDatabase, &options,
		&triggeredBy, &r.CreatedAt, &r.UpdatedAt, &r.Status, &r.DurationMs, &r.ErrorMessage, &startedAt, &completedAt,
		&r.SnapshotDatabaseName, &r.SnapshotDatabaseType, &r.SnapshotFilename, &r.TargetServerName, &r.TriggeredByName); err != nil {
		return nil, err
	}
	r.JobID = ptrString(jobID)
	r.SnapshotID = ptrString(snapshotID)
	r.TargetServerID = ptrString(targetServerID)
	r.TriggeredByUserID = ptrInt64(triggeredBy)
	r.StartedAt = ptrString(startedAt)
	r.CompletedAt = ptrString(completedAt)
	if options != "" {
		_ = json.Unmarshal([]byte(options), &r.Options)
	}
	return r, nil
}

// CreateRestoreWithJob inserts the restore job and its history record in one
// transaction.
func (s *Store) CreateRestoreWithJob(job *model.Job, restore *model.Restore) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := insertJob(tx, job); err != nil {
		return err
	}
	now := model.Now()
	if restore.ID == "" {
		restore.ID = model.NewID()
	}
	restore.OrganizationID = job.OrganizationID
	restore.JobID = &job.ID
	options, _ := json.Marshal(restore.Options)
	if _, err := tx.Exec(`INSERT INTO restores (id, organization_id, backup_job_id, snapshot_id, target_server_id,
		target_database, options, triggered_by_user_id, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		restore.ID, restore.OrganizationID, job.ID, restore.SnapshotID, restore.TargetServerID,
		restore.TargetDatabase, string(options), restore.TriggeredByUserID, now, now); err != nil {
		return err
	}
	return tx.Commit()
}

// RestoreFilter filters restore history listings.
type RestoreFilter struct {
	Status string
	Search string
	Limit  int
}

// ListRestores lists restore history of an organization, newest first.
func (s *Store) ListRestores(orgID string, filter RestoreFilter) ([]model.Restore, error) {
	if filter.Limit <= 0 || filter.Limit > 500 {
		filter.Limit = 100
	}
	query := restoreSelect + ` WHERE r.organization_id = ?`
	args := []any{orgID}
	if status := strings.TrimSpace(filter.Status); status != "" && status != "all" {
		query += ` AND COALESCE(j.status, 'pending') = ?`
		args = append(args, status)
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		like := "%" + strings.ToLower(search) + "%"
		query += ` AND (LOWER(r.id) LIKE ? OR LOWER(r.target_database) LIKE ? OR LOWER(COALESCE(ds.name, '')) LIKE ?
			OR LOWER(COALESCE(snap.database_name, '')) LIKE ? OR LOWER(COALESCE(snap.filename, '')) LIKE ?)`
		args = append(args, like, like, like, like, like)
	}
	query += ` ORDER BY r.created_at DESC, r.id DESC LIMIT ?`
	args = append(args, filter.Limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Restore{}
	for rows.Next() {
		r, err := scanRestore(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *r)
	}
	return out, rows.Err()
}

// GetRestore loads a restore record scoped to an organization.
func (s *Store) GetRestore(orgID, id string) (*model.Restore, error) {
	return scanRestore(s.db.QueryRow(restoreSelect+` WHERE r.id = ? AND r.organization_id = ?`, id, orgID))
}

// FindRestoreByJobID loads the restore record linked to a job.
func (s *Store) FindRestoreByJobID(orgID, jobID string) (*model.Restore, error) {
	return scanRestore(s.db.QueryRow(restoreSelect+` WHERE r.backup_job_id = ? AND r.organization_id = ?`, jobID, orgID))
}
