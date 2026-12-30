package store

import (
	"database/sql"
	"strings"
	"time"

	"databasement/internal/model"
)

const jobSelect = `SELECT j.id, j.organization_id, j.database_server_id, j.backup_id, j.snapshot_id, j.kind, j.status,
	j.trigger_source, j.database_name, j.filename, j.file_size, j.checksum, j.duration_ms, j.error_message, j.logs,
	j.agent_id, j.payload, j.triggered_by_user_id, j.lease_expires_at, j.next_attempt_at, j.attempts, j.started_at,
	j.completed_at, j.created_at, j.updated_at, COALESCE(ds.name, ''), COALESCE(ds.database_type, '')
	FROM backup_jobs j LEFT JOIN database_servers ds ON ds.id = j.database_server_id`

func ptrString(ns sql.NullString) *string {
	if ns.Valid {
		v := ns.String
		return &v
	}
	return nil
}

func ptrInt64(ni sql.NullInt64) *int64 {
	if ni.Valid {
		v := ni.Int64
		return &v
	}
	return nil
}

func scanJob(row rowScanner) (*model.Job, error) {
	j := &model.Job{}
	var serverID, backupID, agentID sql.NullString
	var triggeredBy sql.NullInt64
	var lease, nextAttempt, started, completed sql.NullString
	if err := row.Scan(&j.ID, &j.OrganizationID, &serverID, &backupID, &j.SnapshotID, &j.Kind, &j.Status,
		&j.TriggerSource, &j.DatabaseName, &j.Filename, &j.FileSize, &j.Checksum, &j.DurationMs, &j.ErrorMessage,
		&j.Logs, &agentID, &j.Payload, &triggeredBy, &lease, &nextAttempt, &j.Attempts, &started, &completed,
		&j.CreatedAt, &j.UpdatedAt, &j.ServerName, &j.ServerType); err != nil {
		return nil, err
	}
	j.DatabaseServerID = ptrString(serverID)
	j.BackupID = ptrString(backupID)
	j.AgentID = ptrString(agentID)
	j.TriggeredByUserID = ptrInt64(triggeredBy)
	j.LeaseExpiresAt = ptrString(lease)
	j.NextAttemptAt = ptrString(nextAttempt)
	j.StartedAt = ptrString(started)
	j.CompletedAt = ptrString(completed)
	return j, nil
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func insertJob(db execer, j *model.Job) error {
	now := model.Now()
	if j.ID == "" {
		j.ID = model.NewID()
	}
	if j.Payload == "" {
		j.Payload = "{}"
	}
	if j.Logs == "" {
		j.Logs = "[]"
	}
	if j.Status == "" {
		j.Status = model.JobPending
	}
	if j.Kind == "" {
		j.Kind = model.JobKindBackup
	}
	if j.TriggerSource == "" {
		j.TriggerSource = "manual"
	}
	j.CreatedAt, j.UpdatedAt = now, now
	_, err := db.Exec(`INSERT INTO backup_jobs (id, organization_id, database_server_id, backup_id, snapshot_id, kind,
		status, trigger_source, database_name, payload, triggered_by_user_id, agent_id, logs, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		j.ID, j.OrganizationID, j.DatabaseServerID, j.BackupID, j.SnapshotID, j.Kind, j.Status, j.TriggerSource,
		j.DatabaseName, j.Payload, j.TriggeredByUserID, j.AgentID, j.Logs, now, now)
	return err
}

// CreateJob inserts a pending job.
func (s *Store) CreateJob(j *model.Job) error {
	return insertJob(s.db, j)
}

// GetJob loads a job scoped to an organization.
func (s *Store) GetJob(orgID, id string) (*model.Job, error) {
	return scanJob(s.db.QueryRow(jobSelect+` WHERE j.id = ? AND j.organization_id = ?`, id, orgID))
}

// FindJob loads a job by id without organization scoping.
func (s *Store) FindJob(id string) (*model.Job, error) {
	return scanJob(s.db.QueryRow(jobSelect+` WHERE j.id = ?`, id))
}

// JobFilter filters job listings.
type JobFilter struct {
	Status string
	Kind   string
	Limit  int
}

// ListJobs lists jobs of an organization, newest first.
func (s *Store) ListJobs(orgID string, filter JobFilter) ([]model.Job, error) {
	if filter.Limit <= 0 || filter.Limit > 500 {
		filter.Limit = 100
	}
	query := jobSelect + ` WHERE j.organization_id = ?`
	args := []any{orgID}
	if filter.Status != "" {
		query += ` AND j.status = ?`
		args = append(args, filter.Status)
	}
	if filter.Kind != "" {
		query += ` AND j.kind = ?`
		args = append(args, filter.Kind)
	}
	query += ` ORDER BY j.created_at DESC, j.id DESC LIMIT ?`
	args = append(args, filter.Limit)
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Job{}
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *j)
	}
	return out, rows.Err()
}

// claimJob atomically moves one pending job matching the where clause to running.
func (s *Store) claimJob(where string, args []any, leaseSeconds int, incrementAttempts bool) (*model.Job, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()

	findQuery := `SELECT j.id FROM backup_jobs j WHERE ` + where + ` ORDER BY j.created_at ASC, j.id ASC LIMIT 1`
	var id string
	if err := tx.QueryRow(findQuery, args...).Scan(&id); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	nowStr := now.Format(model.TimeFormat)
	attempts := 0
	if incrementAttempts {
		attempts = 1
	}
	var lease any
	if leaseSeconds > 0 {
		lease = now.Add(time.Duration(leaseSeconds) * time.Second).Format(model.TimeFormat)
	}
	res, err := tx.Exec(`UPDATE backup_jobs SET status = 'running', started_at = COALESCE(started_at, ?), updated_at = ?,
		lease_expires_at = ?, next_attempt_at = NULL, attempts = attempts + ? WHERE id = ? AND status = 'pending'`,
		nowStr, nowStr, lease, attempts, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, sql.ErrNoRows
	}
	job, err := scanJob(tx.QueryRow(jobSelect+` WHERE j.id = ?`, id))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return job, nil
}

// ClaimNextLocalJob claims the oldest pending job that runs in this process
// and whose retry backoff has elapsed.
func (s *Store) ClaimNextLocalJob() (*model.Job, error) {
	now := time.Now().UTC().Format(model.TimeFormat)
	return s.claimJob(`j.status = 'pending' AND j.agent_id IS NULL AND j.kind IN ('backup', 'restore')
		AND (j.next_attempt_at IS NULL OR j.next_attempt_at <= ?)`,
		[]any{now}, 0, true)
}

// ClaimLocalJobByID claims one specific pending local job whose retry backoff
// has elapsed. It is used by CLI commands that run a job synchronously without
// starting the background worker pool.
func (s *Store) ClaimLocalJobByID(id string) (*model.Job, error) {
	now := time.Now().UTC().Format(model.TimeFormat)
	return s.claimJob(`j.id = ? AND j.status = 'pending' AND j.agent_id IS NULL AND j.kind IN ('backup', 'restore')
		AND (j.next_attempt_at IS NULL OR j.next_attempt_at <= ?)`,
		[]any{id, now}, 0, true)
}

// ClaimNextAgentJob claims the oldest pending job targeted at an agent and
// whose retry backoff has elapsed. Only the advertised job kinds are eligible.
func (s *Store) ClaimNextAgentJob(agentID string, leaseSeconds int, kinds []string) (*model.Job, error) {
	if len(kinds) == 0 {
		return nil, sql.ErrNoRows
	}
	now := time.Now().UTC().Format(model.TimeFormat)
	placeholders := make([]string, len(kinds))
	args := []any{agentID}
	for i, kind := range kinds {
		placeholders[i] = "?"
		args = append(args, kind)
	}
	args = append(args, now)
	return s.claimJob(`j.status = 'pending' AND j.agent_id = ? AND j.kind IN (`+strings.Join(placeholders, ",")+`)
		AND (j.next_attempt_at IS NULL OR j.next_attempt_at <= ?)`, args, leaseSeconds, true)
}

// HeartbeatAgentJob extends the lease of a running agent job.
func (s *Store) HeartbeatAgentJob(jobID, agentID string, leaseSeconds int) error {
	lease := time.Now().UTC().Add(time.Duration(leaseSeconds) * time.Second).Format(model.TimeFormat)
	res, err := s.db.Exec(`UPDATE backup_jobs SET lease_expires_at = ?, updated_at = ?
		WHERE id = ? AND agent_id = ? AND status = 'running'`, lease, model.Now(), jobID, agentID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RequeueExpiredAgentJobs retries or fails running agent jobs whose lease
// expired without a heartbeat. Retried jobs wait for the backoff before they
// can be claimed again.
func (s *Store) RequeueExpiredAgentJobs(maxAttempts int, backoff time.Duration) (int, error) {
	now := model.Now()
	rows, err := s.db.Query(`SELECT id, attempts FROM backup_jobs
		WHERE status = 'running' AND agent_id IS NOT NULL AND lease_expires_at IS NOT NULL AND lease_expires_at < ?`, now)
	if err != nil {
		return 0, err
	}
	type expired struct {
		id       string
		attempts int
	}
	var list []expired
	for rows.Next() {
		var e expired
		if err := rows.Scan(&e.id, &e.attempts); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	count := 0
	for _, e := range list {
		if e.attempts < maxAttempts {
			next := time.Now().UTC().Add(backoff).Format(model.TimeFormat)
			_, err = s.db.Exec(`UPDATE backup_jobs SET status = 'pending', lease_expires_at = NULL, next_attempt_at = ?, updated_at = ?
				WHERE id = ? AND status = 'running'`, next, model.Now(), e.id)
		} else {
			_, err = s.db.Exec(`UPDATE backup_jobs SET status = 'failed', error_message = 'Agent lease expired', completed_at = ?,
				lease_expires_at = NULL, next_attempt_at = NULL, updated_at = ? WHERE id = ? AND status = 'running'`,
				model.Now(), model.Now(), e.id)
		}
		if err != nil {
			return count, err
		}
		count++
	}
	return count, nil
}

// RequeueJobForRetry moves a running job back to pending after a failed
// attempt so a worker can retry it once nextAttemptAt has passed. It reports
// whether the job was requeued; a cancelled or finalized job is left alone.
func (s *Store) RequeueJobForRetry(id, nextAttemptAt, errorMessage string, logs []model.LogEntry, durationMs int64) (bool, error) {
	now := model.Now()
	res, err := s.db.Exec(`UPDATE backup_jobs SET status = 'pending', error_message = ?, logs = ?, duration_ms = ?,
		completed_at = NULL, lease_expires_at = NULL, next_attempt_at = ?, updated_at = ?
		WHERE id = ? AND status = 'running'`,
		errorMessage, model.LogsToJSON(logs), durationMs, nextAttemptAt, now, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// UpdateJobLogs replaces the stored log entries of a job.
func (s *Store) UpdateJobLogs(id string, logs []model.LogEntry) error {
	_, err := s.db.Exec(`UPDATE backup_jobs SET logs = ?, updated_at = ? WHERE id = ?`, model.LogsToJSON(logs), model.Now(), id)
	return err
}

// MarkJobFailed records a failed job.
func (s *Store) MarkJobFailed(id, errorMessage string, logs []model.LogEntry, durationMs int64) error {
	now := model.Now()
	_, err := s.db.Exec(`UPDATE backup_jobs SET status = 'failed', error_message = ?, logs = ?, duration_ms = ?,
		completed_at = ?, lease_expires_at = NULL, next_attempt_at = NULL, updated_at = ? WHERE id = ? AND status != 'cancelled'`,
		errorMessage, model.LogsToJSON(logs), durationMs, now, now, id)
	return err
}

// MarkJobCompleted records a completed restore or discovery job.
func (s *Store) MarkJobCompleted(id string, logs []model.LogEntry, durationMs int64) error {
	now := model.Now()
	_, err := s.db.Exec(`UPDATE backup_jobs SET status = 'completed', error_message = '', logs = ?, duration_ms = ?,
		completed_at = ?, lease_expires_at = NULL, next_attempt_at = NULL, updated_at = ? WHERE id = ? AND status != 'cancelled'`,
		model.LogsToJSON(logs), durationMs, now, now, id)
	return err
}

// CancelJob marks a pending or running job as cancelled.
func (s *Store) CancelJob(id string) (bool, error) {
	now := model.Now()
	res, err := s.db.Exec(`UPDATE backup_jobs SET status = 'cancelled', error_message = 'Cancelled by user',
		completed_at = ?, lease_expires_at = NULL, next_attempt_at = NULL, updated_at = ?
		WHERE id = ? AND status IN ('pending', 'running')`, now, now, id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// ResetStaleLocalJobsOnStartup fails jobs that were running in a previous
// process so they do not stay "running" forever after a crash or restart.
func (s *Store) ResetStaleLocalJobsOnStartup() (int, error) {
	now := model.Now()
	res, err := s.db.Exec(`UPDATE backup_jobs SET status = 'failed', error_message = 'Server restarted while job was running',
		completed_at = ?, updated_at = ? WHERE status = 'running' AND agent_id IS NULL`, now, now)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}
