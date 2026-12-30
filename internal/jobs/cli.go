package jobs

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"databasement/internal/model"
)

// RunBackupSync triggers a backup configuration and executes its local jobs
// synchronously until they reach a final status. It does not start the worker
// pool, scheduler or housekeeping loops. Jobs assigned to a remote agent are
// left pending for the agent to claim and are returned as-is.
func (s *Service) RunBackupSync(ctx context.Context, orgID, backupID string) ([]model.Job, error) {
	created, err := s.TriggerBackup(ctx, orgID, backupID, nil, "manual")
	if err != nil {
		return nil, err
	}
	return s.runJobsToCompletion(ctx, created)
}

// RunBackupConfigSync triggers a backup configuration directly, including
// configurations whose retention policy is "forever" (TriggerBackup lists
// backups by retention, which would miss them). The given backup must already
// belong to orgID. Local jobs run synchronously; agent jobs stay pending.
func (s *Service) RunBackupConfigSync(ctx context.Context, backup *model.Backup) ([]model.Job, error) {
	if backup == nil {
		return nil, errors.New("backup configuration is required")
	}
	created, err := s.triggerBackupConfig(ctx, backup, nil, "manual")
	if err != nil {
		return nil, err
	}
	return s.runJobsToCompletion(ctx, created)
}

func (s *Service) runJobsToCompletion(ctx context.Context, created []model.Job) ([]model.Job, error) {
	results := make([]model.Job, 0, len(created))
	for i := range created {
		job := created[i]
		if job.AgentID != nil {
			results = append(results, job)
			continue
		}
		final, err := s.runLocalJobToCompletion(ctx, job.ID)
		if err != nil {
			return results, err
		}
		results = append(results, *final)
	}
	return results, nil
}

func (s *Service) runLocalJobToCompletion(ctx context.Context, jobID string) (*model.Job, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		job, err := s.store.FindJob(jobID)
		if err != nil {
			return nil, err
		}
		switch job.Status {
		case model.JobCompleted, model.JobFailed, model.JobCancelled:
			return job, nil
		}
		if job.Status != model.JobPending {
			// Claimed by another process (for example a running server worker).
			// Wait briefly and read the outcome.
			if err := sleepContext(ctx, 100*time.Millisecond); err != nil {
				return job, err
			}
			continue
		}
		if job.NextAttemptAt != nil {
			if next := model.ParseTime(*job.NextAttemptAt); !next.IsZero() {
				if wait := time.Until(next); wait > 0 {
					if err := sleepContext(ctx, wait); err != nil {
						return job, err
					}
				}
			}
		}
		claimed, err := s.store.ClaimLocalJobByID(jobID)
		if errors.Is(err, sql.ErrNoRows) {
			// The job can be momentarily unclaimable while the backoff deadline
			// rounds to the stored second, or another process claimed it.
			if err := sleepContext(ctx, 100*time.Millisecond); err != nil {
				return job, err
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		s.runLocalJob(ctx, claimed)
	}
}

func sleepContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
