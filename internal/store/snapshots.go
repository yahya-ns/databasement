package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"databasement/internal/model"
)

// ErrJobCancelled is returned when finishing a job that was cancelled while it
// was running.
var ErrJobCancelled = errors.New("job was cancelled")

const snapshotSelect = `SELECT snap.id, snap.organization_id, snap.backup_job_id, snap.database_server_id, snap.backup_id,
	snap.database_name, snap.database_type, snap.filename, snap.file_size, snap.checksum, snap.compression_type,
	snap.method, snap.comment, snap.locked, snap.deleting, snap.metadata, snap.triggered_by_user_id, snap.started_at, snap.created_at,
	COALESCE(ds.name, '')
	FROM snapshots snap LEFT JOIN database_servers ds ON ds.id = snap.database_server_id`

func (s *Store) scanSnapshot(row rowScanner) (*model.Snapshot, error) {
	snap := &model.Snapshot{}
	var jobID, serverID, backupID sql.NullString
	var triggeredBy sql.NullInt64
	var locked, deleting int
	var metadata string
	if err := row.Scan(&snap.ID, &snap.OrganizationID, &jobID, &serverID, &backupID,
		&snap.DatabaseName, &snap.DatabaseType, &snap.Filename, &snap.FileSize, &snap.Checksum, &snap.CompressionType,
		&snap.Method, &snap.Comment, &locked, &deleting, &metadata, &triggeredBy, &snap.StartedAt, &snap.CreatedAt,
		&snap.ServerName); err != nil {
		return nil, err
	}
	snap.BackupJobID = ptrString(jobID)
	snap.DatabaseServerID = ptrString(serverID)
	snap.BackupID = ptrString(backupID)
	snap.TriggeredByUserID = ptrInt64(triggeredBy)
	snap.Locked = locked == 1
	snap.Deleting = deleting == 1
	snap.Metadata = map[string]any{}
	if metadata != "" {
		_ = json.Unmarshal([]byte(metadata), &snap.Metadata)
	}
	snap.Files = []model.SnapshotFile{}
	return snap, nil
}

func (s *Store) loadSnapshotFiles(snap *model.Snapshot) error {
	rows, err := s.db.Query(`SELECT id, snapshot_id, volume_id, volume_name, status, file_exists, file_verified_at, error, created_at
		FROM snapshot_files WHERE snapshot_id = ? ORDER BY created_at ASC`, snap.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	snap.Files = []model.SnapshotFile{}
	for rows.Next() {
		var f model.SnapshotFile
		var volumeID sql.NullString
		var verifiedAt sql.NullString
		var exists int
		if err := rows.Scan(&f.ID, &f.SnapshotID, &volumeID, &f.VolumeName, &f.Status, &exists, &verifiedAt, &f.Error, &f.CreatedAt); err != nil {
			return err
		}
		f.VolumeID = ptrString(volumeID)
		f.FileExists = exists == 1
		f.FileVerifiedAt = ptrString(verifiedAt)
		snap.Files = append(snap.Files, f)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	snap.FileMissing = len(snap.Files) > 0 && !snap.HasExistingFile()
	return nil
}

// SnapshotFilter filters snapshot listings.
type SnapshotFilter struct {
	ServerID    string
	Search      string
	FileMissing *bool
	Limit       int
}

// ListSnapshots lists snapshots of an organization, newest first.
func (s *Store) ListSnapshots(orgID string, filter SnapshotFilter) ([]model.Snapshot, error) {
	if filter.Limit <= 0 || filter.Limit > 500 {
		filter.Limit = 100
	}
	query := snapshotSelect + ` WHERE snap.organization_id = ?`
	args := []any{orgID}
	if filter.ServerID != "" {
		query += ` AND snap.database_server_id = ?`
		args = append(args, filter.ServerID)
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		like := "%" + strings.ToLower(search) + "%"
		query += ` AND (LOWER(snap.database_name) LIKE ? OR LOWER(snap.filename) LIKE ? OR LOWER(snap.comment) LIKE ?
			OR LOWER(snap.id) LIKE ? OR LOWER(snap.database_type) LIKE ? OR LOWER(snap.method) LIKE ?
			OR LOWER(COALESCE(ds.name, '')) LIKE ? OR LOWER(COALESCE(ds.host, '')) LIKE ?)`
		args = append(args, like, like, like, like, like, like, like, like)
	}
	if filter.FileMissing != nil {
		const missingExpr = `(EXISTS (SELECT 1 FROM snapshot_files sf WHERE sf.snapshot_id = snap.id AND sf.status = 'completed')
			AND NOT EXISTS (SELECT 1 FROM snapshot_files sf WHERE sf.snapshot_id = snap.id AND sf.status = 'completed' AND sf.file_exists = 1))`
		if *filter.FileMissing {
			query += ` AND ` + missingExpr
		} else {
			query += ` AND NOT ` + missingExpr
		}
	}
	query += ` ORDER BY snap.created_at DESC, snap.id DESC LIMIT ?`
	args = append(args, filter.Limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	var out []model.Snapshot
	for rows.Next() {
		snap, err := s.scanSnapshot(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *snap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.loadSnapshotFiles(&out[i]); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []model.Snapshot{}
	}
	return out, nil
}

// GetSnapshot loads a snapshot scoped to an organization with its files.
func (s *Store) GetSnapshot(orgID, id string) (*model.Snapshot, error) {
	snap, err := s.scanSnapshot(s.db.QueryRow(snapshotSelect+` WHERE snap.id = ? AND snap.organization_id = ?`, id, orgID))
	if err != nil {
		return nil, err
	}
	if err := s.loadSnapshotFiles(snap); err != nil {
		return nil, err
	}
	return snap, nil
}

// FindSnapshot loads a snapshot by id without organization scoping.
func (s *Store) FindSnapshot(id string) (*model.Snapshot, error) {
	snap, err := s.scanSnapshot(s.db.QueryRow(snapshotSelect+` WHERE snap.id = ?`, id))
	if err != nil {
		return nil, err
	}
	if err := s.loadSnapshotFiles(snap); err != nil {
		return nil, err
	}
	return snap, nil
}

// ListSnapshotsForBackup returns all snapshots of a backup config, oldest
// first, with files.
func (s *Store) ListSnapshotsForBackup(backupID string) ([]model.Snapshot, error) {
	rows, err := s.db.Query(snapshotSelect+` WHERE snap.backup_id = ? ORDER BY snap.created_at ASC, snap.id ASC`, backupID)
	if err != nil {
		return nil, err
	}
	var out []model.Snapshot
	for rows.Next() {
		snap, err := s.scanSnapshot(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *snap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.loadSnapshotFiles(&out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CompleteBackupJob atomically inserts the snapshot and its files and marks
// the backup job completed. If the job was cancelled in the meantime it
// returns ErrJobCancelled without creating anything.
func (s *Store) CompleteBackupJob(jobID string, snap *model.Snapshot, files []model.SnapshotFile, logs []model.LogEntry, durationMs int64) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var status string
	if err := tx.QueryRow(`SELECT status FROM backup_jobs WHERE id = ?`, jobID).Scan(&status); err != nil {
		return err
	}
	if status == model.JobCancelled {
		return ErrJobCancelled
	}

	now := model.Now()
	snap.ID = model.NewID()
	snap.BackupJobID = &jobID
	snap.CreatedAt = now
	if snap.Metadata == nil {
		snap.Metadata = map[string]any{}
	}
	meta, _ := json.Marshal(snap.Metadata)
	if _, err := tx.Exec(`INSERT INTO snapshots (id, organization_id, backup_job_id, database_server_id, backup_id,
		database_name, database_type, filename, file_size, checksum, compression_type, method, comment, locked,
		metadata, triggered_by_user_id, started_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		snap.ID, snap.OrganizationID, jobID, snap.DatabaseServerID, snap.BackupID, snap.DatabaseName, snap.DatabaseType,
		snap.Filename, snap.FileSize, snap.Checksum, snap.CompressionType, snap.Method, snap.Comment, boolInt(snap.Locked),
		string(meta), snap.TriggeredByUserID, snap.StartedAt, now); err != nil {
		return err
	}
	for i := range files {
		f := &files[i]
		f.ID = model.NewID()
		f.SnapshotID = snap.ID
		f.CreatedAt = now
		if f.Status == "" {
			f.Status = "completed"
		}
		if !f.FileExists && f.Status == "completed" {
			f.FileExists = true
		}
		if _, err := tx.Exec(`INSERT INTO snapshot_files (id, snapshot_id, volume_id, volume_name, status, file_exists, error, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, f.ID, f.SnapshotID, f.VolumeID, f.VolumeName, f.Status, boolInt(f.FileExists), f.Error, now); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`UPDATE backup_jobs SET status = 'completed', error_message = '', snapshot_id = ?, filename = ?,
		file_size = ?, checksum = ?, logs = ?, duration_ms = ?, completed_at = ?, lease_expires_at = NULL, updated_at = ?
		WHERE id = ?`,
		snap.ID, snap.Filename, snap.FileSize, snap.Checksum, model.LogsToJSON(logs), durationMs, now, now, jobID); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateSnapshotComment updates the comment of a snapshot.
func (s *Store) UpdateSnapshotComment(orgID, id, comment string) error {
	res, err := s.db.Exec(`UPDATE snapshots SET comment = ? WHERE id = ? AND organization_id = ?`, comment, id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// SetSnapshotLocked toggles the lock flag of a snapshot.
func (s *Store) SetSnapshotLocked(orgID, id string, locked bool) error {
	res, err := s.db.Exec(`UPDATE snapshots SET locked = ? WHERE id = ? AND organization_id = ?`, boolInt(locked), id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// DeleteSnapshotRow deletes a snapshot record (files cascade) scoped to org.
func (s *Store) DeleteSnapshotRow(orgID, id string) error {
	res, err := s.db.Exec(`DELETE FROM snapshots WHERE id = ? AND organization_id = ?`, id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// MarkSnapshotFileMissing flips file_exists when a stored copy could not be
// removed.
func (s *Store) MarkSnapshotFileMissing(fileID string) error {
	_, err := s.db.Exec(`UPDATE snapshot_files SET status = 'deleted', file_exists = 0 WHERE id = ?`, fileID)
	return err
}

// ListSnapshotsForVerification returns every snapshot with a stored filename
// and its files. An empty orgID covers all organizations.
func (s *Store) ListSnapshotsForVerification(orgID string) ([]model.Snapshot, error) {
	query := snapshotSelect + ` WHERE snap.filename != ''`
	args := []any{}
	if orgID != "" {
		query += ` AND snap.organization_id = ?`
		args = append(args, orgID)
	}
	query += ` ORDER BY snap.created_at ASC, snap.id ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	var out []model.Snapshot
	for rows.Next() {
		snap, err := s.scanSnapshot(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *snap)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if err := s.loadSnapshotFiles(&out[i]); err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []model.Snapshot{}
	}
	return out, nil
}

// SetSnapshotFileVerification records the result of checking whether a stored
// copy still exists on its volume.
func (s *Store) SetSnapshotFileVerification(fileID string, exists bool, verifiedAt string) error {
	_, err := s.db.Exec(`UPDATE snapshot_files SET file_exists = ?, file_verified_at = ? WHERE id = ?`,
		boolInt(exists), verifiedAt, fileID)
	return err
}

// ListDeletableSnapshotIDs returns the ids of snapshots in an organization
// that may be deleted: unlocked, not already being deleted, and not linked to
// an in-progress backup job. When allMatching is false only the given ids are
// considered; otherwise every snapshot matching filter is returned.
func (s *Store) ListDeletableSnapshotIDs(orgID string, ids []string, allMatching bool, filter SnapshotFilter) ([]string, error) {
	if !allMatching && len(ids) == 0 {
		return []string{}, nil
	}
	query := `SELECT snap.id FROM snapshots snap
		LEFT JOIN database_servers ds ON ds.id = snap.database_server_id
		LEFT JOIN backup_jobs j ON j.id = snap.backup_job_id
		WHERE snap.organization_id = ? AND snap.locked = 0 AND snap.deleting = 0
		AND (j.id IS NULL OR j.status NOT IN ('pending', 'running'))`
	args := []any{orgID}
	if !allMatching {
		placeholders := make([]string, len(ids))
		for i, id := range ids {
			placeholders[i] = "?"
			args = append(args, id)
		}
		query += ` AND snap.id IN (` + strings.Join(placeholders, ",") + `)`
	}
	if allMatching {
		if filter.ServerID != "" {
			query += ` AND snap.database_server_id = ?`
			args = append(args, filter.ServerID)
		}
		if search := strings.TrimSpace(filter.Search); search != "" {
			like := "%" + strings.ToLower(search) + "%"
			query += ` AND (LOWER(snap.database_name) LIKE ? OR LOWER(snap.filename) LIKE ? OR LOWER(snap.comment) LIKE ?
				OR LOWER(snap.id) LIKE ? OR LOWER(snap.database_type) LIKE ? OR LOWER(snap.method) LIKE ?
				OR LOWER(COALESCE(ds.name, '')) LIKE ? OR LOWER(COALESCE(ds.host, '')) LIKE ?)`
			args = append(args, like, like, like, like, like, like, like, like)
		}
		if filter.FileMissing != nil {
			const missingExpr = `(EXISTS (SELECT 1 FROM snapshot_files sf WHERE sf.snapshot_id = snap.id AND sf.status = 'completed')
				AND NOT EXISTS (SELECT 1 FROM snapshot_files sf WHERE sf.snapshot_id = snap.id AND sf.status = 'completed' AND sf.file_exists = 1))`
			if *filter.FileMissing {
				query += ` AND ` + missingExpr
			} else {
				query += ` AND NOT ` + missingExpr
			}
		}
	}
	query += ` ORDER BY snap.created_at ASC, snap.id ASC`
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetSnapshotsDeleting marks snapshots as queued for deletion or clears it.
func (s *Store) SetSnapshotsDeleting(ids []string, deleting bool) error {
	if len(ids) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE snapshots SET deleting = ? WHERE id = ?`, boolInt(deleting), id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ResetDeletingSnapshotsOnStartup clears the deleting flag left by a previous
// process so snapshots can be deleted again.
func (s *Store) ResetDeletingSnapshotsOnStartup() (int, error) {
	res, err := s.db.Exec(`UPDATE snapshots SET deleting = 0 WHERE deleting = 1`)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// DeleteSnapshotFileRow forgets a stored copy whose file is gone.
func (s *Store) DeleteSnapshotFileRow(fileID string) error {
	_, err := s.db.Exec(`DELETE FROM snapshot_files WHERE id = ?`, fileID)
	return err
}

// SetSnapshotFileError records why a stored copy could not be deleted.
func (s *Store) SetSnapshotFileError(fileID, message string) error {
	_, err := s.db.Exec(`UPDATE snapshot_files SET error = ? WHERE id = ?`, message, fileID)
	return err
}

// MarkSnapshotFileVerified stamps the verification time without changing the
// known existence state, used when the volume could not be reached.
func (s *Store) MarkSnapshotFileVerified(fileID, verifiedAt string) error {
	_, err := s.db.Exec(`UPDATE snapshot_files SET file_verified_at = ? WHERE id = ?`, verifiedAt, fileID)
	return err
}
