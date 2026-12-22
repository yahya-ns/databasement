package jobs

import (
	"context"
	"time"

	"github.com/robfig/cron/v3"

	"databasement/internal/model"
)

func (s *Service) schedulerLoop(ctx context.Context) {
	defer s.schedulerRunning.Store(false)
	interval := s.ScheduleInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.RunDueSchedules(ctx)
			s.RunDueSnapshotVerification(ctx)
		}
	}
}

// RunDueSchedules checks every schedule once and triggers backups whose next
// cron occurrence since the schedule's watermark has passed.
func (s *Service) RunDueSchedules(ctx context.Context) {
	schedules, err := s.store.ListAllSchedules()
	if err != nil {
		s.logger.Printf("scheduler: list schedules: %v", err)
		return
	}
	now := s.now().UTC()
	for _, sc := range schedules {
		if ctx.Err() != nil {
			return
		}
		parser, err := cron.ParseStandard(sc.Expression)
		if err != nil {
			s.logger.Printf("scheduler: schedule %s has invalid expression %q: %v", sc.ID, sc.Expression, err)
			continue
		}
		last := now.Add(-time.Minute)
		if sc.LastCheckedAt != nil {
			if parsed := model.ParseTime(*sc.LastCheckedAt); !parsed.IsZero() {
				last = parsed
			}
		}
		if parser.Next(last).After(now) {
			continue
		}
		s.fireSchedule(ctx, &sc, now)
		_ = s.store.TouchScheduleChecked(sc.ID, now.Format(model.TimeFormat))
	}
}

func (s *Service) fireSchedule(ctx context.Context, sc *model.Schedule, now time.Time) {
	backups, err := s.store.BackupsBySchedule(sc.ID)
	if err != nil {
		s.logger.Printf("scheduler: list backups for schedule %s: %v", sc.ID, err)
		return
	}
	for _, backup := range backups {
		if _, err := s.TriggerBackup(ctx, backup.OrganizationID, backup.ID, nil, "scheduled"); err != nil {
			s.logger.Printf("scheduler: trigger backup %s for schedule %s: %v", backup.ID, sc.ID, err)
			// TriggerBackup creates no job row when preflight fails, so store
			// a failed job to surface the problem in the UI.
			s.recordScheduledFailure(backup, now, err)
		}
	}
}

func (s *Service) recordScheduledFailure(backup model.Backup, now time.Time, cause error) {
	job := &model.Job{
		OrganizationID:   backup.OrganizationID,
		DatabaseServerID: &backup.DatabaseServerID,
		BackupID:         &backup.ID,
		Kind:             model.JobKindBackup,
		TriggerSource:    "scheduled",
		DatabaseName:     backup.DatabaseIncludePattern,
		ErrorMessage:     "",
	}
	if err := s.store.CreateJob(job); err != nil {
		return
	}
	_ = s.store.MarkJobFailed(job.ID, cause.Error(), []model.LogEntry{{
		Time:    now.Format(model.TimeFormat),
		Level:   "error",
		Message: cause.Error(),
	}}, 0)
}

func (s *Service) housekeepingLoop(ctx context.Context) {
	interval := s.HousekeepingInterval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.RunHousekeeping(ctx)
		}
	}
}

// RunHousekeeping requeues agent jobs with expired leases and prunes expired
// sessions.
func (s *Service) RunHousekeeping(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	policy := s.jobPolicy()
	if n, err := s.store.RequeueExpiredAgentJobs(policy.tries, policy.backoff); err != nil {
		s.logger.Printf("housekeeping: requeue expired agent jobs: %v", err)
	} else if n > 0 {
		s.logger.Printf("housekeeping: requeued or failed %d agent job(s) with expired leases", n)
	}
	if err := s.store.DeleteExpiredSessions(); err != nil {
		s.logger.Printf("housekeeping: delete expired sessions: %v", err)
	}
}
