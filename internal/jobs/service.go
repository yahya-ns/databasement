package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"databasement/internal/engine"
	"databasement/internal/mail"
	"databasement/internal/model"
	"databasement/internal/store"
)

const defaultPollInterval = 500 * time.Millisecond

// Service owns the embedded worker pool, scheduler and agent job handling.
type Service struct {
	store   *store.Store
	engine  *engine.Engine
	logger  *log.Logger
	workers int

	// Test hooks: override the loop intervals.
	PollInterval         time.Duration
	ScheduleInterval     time.Duration
	HousekeepingInterval time.Duration

	now func() time.Time

	// ChannelSenders maps a notification channel type to its delivery
	// implementation. A missing sender logs a warning and never fails a job.
	ChannelSenders map[string]ChannelSender

	// MailConfig is the global SMTP configuration used by email channels.
	MailConfig mail.Config

	// execLocalHook is a test hook overriding executeLocal. Nil in production.
	execLocalHook func(ctx context.Context, job *model.Job, logs *logBuffer, started time.Time) (bool, error)

	wake chan struct{}

	mu      sync.Mutex
	running map[string]context.CancelFunc

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	schedulerRunning atomic.Bool
}

// WorkerCount returns the configured number of local job workers.
func (s *Service) WorkerCount() int {
	return s.workers
}

// SchedulerRunning reports whether the background scheduler loop is active.
func (s *Service) SchedulerRunning() bool {
	return s.schedulerRunning.Load()
}

// New creates a job service. Call Start to launch the background loops.
func New(st *store.Store, eng *engine.Engine, logger *log.Logger, workers int) *Service {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	if workers < 1 {
		workers = 1
	}
	if workers > 32 {
		workers = 32
	}
	if eng == nil {
		eng = engine.New()
	}
	svc := &Service{
		store:                st,
		engine:               eng,
		logger:               logger,
		workers:              workers,
		PollInterval:         defaultPollInterval,
		ScheduleInterval:     30 * time.Second,
		HousekeepingInterval: 30 * time.Second,
		now:                  time.Now,
		wake:                 make(chan struct{}, 1),
		running:              map[string]context.CancelFunc{},
	}
	svc.ChannelSenders = defaultChannelSenders(svc)
	return svc
}

// Start launches the workers, scheduler and housekeeping loops. It returns
// immediately; call Stop to wait for them to finish.
func (s *Service) Start(parent context.Context) {
	s.ctx, s.cancel = context.WithCancel(parent)
	if n, err := s.store.ResetStaleLocalJobsOnStartup(); err != nil {
		s.logger.Printf("jobs: reset stale jobs: %v", err)
	} else if n > 0 {
		s.logger.Printf("jobs: marked %d interrupted job(s) as failed after restart", n)
	}
	for i := 0; i < s.workers; i++ {
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.workerLoop(s.ctx)
		}()
	}
	s.schedulerRunning.Store(true)
	s.wg.Add(2)
	go func() {
		defer s.wg.Done()
		s.schedulerLoop(s.ctx)
	}()
	go func() {
		defer s.wg.Done()
		s.housekeepingLoop(s.ctx)
	}()
	s.wakeWorkers()
}

// Stop cancels all loops and waits for them to finish.
func (s *Service) Stop() {
	if s.cancel != nil {
		s.cancel()
	}
	s.wg.Wait()
}

func (s *Service) wakeWorkers() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// CancelLocal cancels the context of a running local job, if this process is
// executing it. The job row is marked cancelled separately by the caller.
func (s *Service) CancelLocal(jobID string) {
	s.mu.Lock()
	cancel := s.running[jobID]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (s *Service) workerLoop(ctx context.Context) {
	poll := s.PollInterval
	if poll <= 0 {
		poll = defaultPollInterval
	}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
		case <-timer.C:
		}
		for {
			if ctx.Err() != nil {
				return
			}
			job, err := s.store.ClaimNextLocalJob()
			if err != nil {
				if !errors.Is(err, sql.ErrNoRows) {
					s.logger.Printf("jobs: claim next job: %v", err)
				}
				break
			}
			s.runLocalJob(ctx, job)
		}
		timer.Reset(poll)
	}
}

// jobPolicy is the effective retry/timeout configuration for one attempt.
type jobPolicy struct {
	tries   int
	timeout time.Duration
	backoff time.Duration
}

// jobPolicy resolves the global backup job settings, falling back to the
// defaults when the store has no usable value.
func (s *Service) jobPolicy() jobPolicy {
	settings, err := s.store.BackupSettings()
	if err != nil {
		s.logger.Printf("jobs: load backup settings: %v", err)
		settings = model.DefaultBackupSettings()
	}
	policy := jobPolicy{
		tries:   settings.JobTries,
		timeout: time.Duration(settings.JobTimeout) * time.Second,
		backoff: time.Duration(settings.JobBackoff) * time.Second,
	}
	if policy.tries < 1 {
		policy.tries = model.DefaultJobTries
	}
	if policy.timeout <= 0 {
		policy.timeout = time.Duration(model.DefaultJobTimeoutSeconds) * time.Second
	}
	if policy.backoff < 0 {
		policy.backoff = 0
	}
	return policy
}

func (s *Service) runLocalJob(parent context.Context, job *model.Job) {
	policy := s.jobPolicy()
	ctx, cancel := context.WithCancel(parent)
	if policy.timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, policy.timeout)
	}
	s.mu.Lock()
	s.running[job.ID] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.running, job.ID)
		s.mu.Unlock()
		cancel()
	}()

	logs := &logBuffer{store: s.store, jobID: job.ID, entries: model.LogsFromJSON(job.Logs)}
	started := time.Now()
	exec := s.executeLocal
	if s.execLocalHook != nil {
		exec = s.execLocalHook
	}
	completed, err := exec(ctx, job, logs, started)
	duration := time.Since(started).Milliseconds()
	if err != nil {
		cancelled := errors.Is(ctx.Err(), context.Canceled)
		timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded)
		summary := err.Error()
		switch {
		case cancelled:
			summary = "Job cancelled: " + summary
		case timedOut:
			summary = fmt.Sprintf("Job timed out after %s: %s", policy.timeout, summary)
		}
		if !cancelled && job.Attempts < policy.tries && !errors.Is(err, engine.ErrStorageQuotaExceeded) {
			logs.Log("warning", fmt.Sprintf("Attempt %d of %d failed: %s. Retrying in %s.",
				job.Attempts, policy.tries, summary, policy.backoff))
			nextAttemptAt := time.Now().UTC().Add(policy.backoff).Format(model.TimeFormat)
			requeued, requeueErr := s.store.RequeueJobForRetry(job.ID, nextAttemptAt, summary, logs.Snapshot(), duration)
			if requeueErr != nil {
				s.logger.Printf("jobs: requeue job %s for retry: %v", job.ID, requeueErr)
			} else if requeued {
				s.logger.Printf("jobs: job %s attempt %d/%d failed, retrying in %s", job.ID, job.Attempts, policy.tries, policy.backoff)
				return
			}
		}
		logs.Log("error", summary)
		_ = logs.Flush()
		if markErr := s.store.MarkJobFailed(job.ID, summary, logs.Snapshot(), duration); markErr != nil {
			s.logger.Printf("jobs: mark job %s failed: %v", job.ID, markErr)
		} else if !cancelled {
			s.notifyJobEvent(job, "failure", errors.New(summary), nil)
		}
		return
	}
	if completed {
		return
	}
	if err := s.store.MarkJobCompleted(job.ID, logs.Snapshot(), duration); err != nil {
		s.logger.Printf("jobs: mark job %s completed: %v", job.ID, err)
	} else if final, findErr := s.store.FindJob(job.ID); findErr == nil && final.Status == model.JobCompleted {
		s.notifyJobEvent(job, "success", nil, nil)
	}
}

// executeLocal runs a claimed local job. It returns completed=true when the
// job row was already finalized inside the function (backup success).
func (s *Service) executeLocal(ctx context.Context, job *model.Job, logs *logBuffer, started time.Time) (bool, error) {
	switch job.Kind {
	case model.JobKindBackup:
		return s.executeBackup(ctx, job, logs, started)
	case model.JobKindRestore:
		wo, err := s.BuildRestoreWorkOrder(job)
		if err != nil {
			return false, err
		}
		if err := s.engine.Restore(ctx, wo, engine.FuncLogger(logs.Log)); err != nil {
			return false, err
		}
		logs.Log("success", "Restore completed successfully")
		return false, nil
	case model.JobKindDiscover:
		wo, err := s.BuildDiscoverWorkOrder(job)
		if err != nil {
			return false, err
		}
		names, err := s.engine.Discover(ctx, wo, engine.FuncLogger(logs.Log))
		if err != nil {
			return false, err
		}
		logs.Log("info", fmt.Sprintf("Discovered %d database(s)", len(names)))
		return false, nil
	default:
		return false, fmt.Errorf("unsupported job kind: %s", job.Kind)
	}
}

func snapshotFromResult(job *model.Job, res *engine.BackupResult) (*model.Snapshot, []model.SnapshotFile) {
	method := "manual"
	if job.TriggerSource == "scheduled" {
		method = "scheduled"
	}
	dbName := res.DatabaseName
	if dbName == "" {
		dbName = job.DatabaseName
	}
	if dbName == "" {
		dbName = model.AllDatabasesName
	}
	snap := &model.Snapshot{
		OrganizationID:    job.OrganizationID,
		DatabaseServerID:  job.DatabaseServerID,
		BackupID:          job.BackupID,
		DatabaseName:      dbName,
		DatabaseType:      res.DatabaseType,
		Filename:          res.Filename,
		FileSize:          res.FileSize,
		Checksum:          res.Checksum,
		CompressionType:   res.CompressionType,
		Method:            method,
		Metadata:          res.Metadata,
		TriggeredByUserID: job.TriggeredByUserID,
		StartedAt:         res.StartedAt,
	}
	if snap.Metadata == nil {
		snap.Metadata = map[string]any{}
	}
	if res.DumpFormat != "" {
		snap.Metadata["dump_format"] = res.DumpFormat
	}
	if snap.StartedAt == "" {
		snap.StartedAt = model.Now()
	}
	files := make([]model.SnapshotFile, 0, len(res.Files))
	for _, tf := range res.Files {
		volumeID := tf.VolumeID
		status := tf.Status
		if status == "" {
			status = "completed"
		}
		files = append(files, model.SnapshotFile{
			VolumeID:   &volumeID,
			VolumeName: tf.VolumeName,
			Status:     status,
			FileExists: status == "completed",
			Error:      tf.Error,
		})
	}
	return snap, files
}

func (s *Service) executeBackup(ctx context.Context, job *model.Job, logs *logBuffer, started time.Time) (bool, error) {
	wo, err := s.BuildBackupWorkOrder(job)
	if err != nil {
		return false, err
	}
	res, err := s.engine.Backup(ctx, wo, engine.FuncLogger(logs.Log))
	if err != nil {
		if res != nil {
			// Keep the partial transfer details in the log for diagnosis.
			for _, f := range res.Files {
				if f.Error != "" {
					logs.Log("error", fmt.Sprintf("Volume %s: %s", f.VolumeName, f.Error))
				}
			}
		}
		return false, err
	}
	snap, files := snapshotFromResult(job, res)
	if snap.DatabaseType == "" {
		snap.DatabaseType = wo.Server.Type
	}
	duration := time.Since(started).Milliseconds()
	if err := s.store.CompleteBackupJob(job.ID, snap, files, logs.Snapshot(), duration); err != nil {
		if errors.Is(err, store.ErrJobCancelled) {
			logs.Log("warning", "Job was cancelled before the snapshot could be recorded")
			return true, nil
		}
		return false, err
	}
	if job.BackupID != nil && *job.BackupID != "" {
		s.ApplyRetention(ctx, *job.BackupID)
	}
	s.notifyJobEvent(job, "success", nil, snap)
	return true, nil
}

// logBuffer collects structured log entries for a job and periodically flushes
// them to the database so the UI can show live progress.
type logBuffer struct {
	mu        sync.Mutex
	store     *store.Store
	jobID     string
	entries   []model.LogEntry
	lastFlush time.Time
}

func (b *logBuffer) Log(level, message string) {
	b.mu.Lock()
	b.entries = append(b.entries, model.LogEntry{
		Time:    time.Now().UTC().Format(model.TimeFormat),
		Level:   level,
		Message: message,
	})
	snapshot := append([]model.LogEntry(nil), b.entries...)
	shouldFlush := b.store != nil && b.jobID != "" && time.Since(b.lastFlush) > time.Second
	if shouldFlush {
		b.lastFlush = time.Now()
	}
	b.mu.Unlock()
	if shouldFlush {
		_ = b.store.UpdateJobLogs(b.jobID, snapshot)
	}
}

func (b *logBuffer) Snapshot() []model.LogEntry {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]model.LogEntry(nil), b.entries...)
}

func (b *logBuffer) Flush() error {
	if b.store == nil || b.jobID == "" {
		return nil
	}
	return b.store.UpdateJobLogs(b.jobID, b.Snapshot())
}

// DeleteSnapshot removes a snapshot's stored files and then its row. Locked
// snapshots and snapshots with a file that could not be removed are kept.
func (s *Service) DeleteSnapshot(ctx context.Context, orgID, id string) error {
	snap, err := s.store.GetSnapshot(orgID, id)
	if err != nil {
		return err
	}
	if snap.Locked {
		return ErrLocked
	}
	if err := s.deleteSnapshotRecord(ctx, snap); err != nil {
		return err
	}
	return nil
}

func (s *Service) deleteSnapshotRecord(ctx context.Context, snap *model.Snapshot) error {
	for _, f := range snap.Files {
		if f.VolumeID == nil || !f.FileExists || f.Status != "completed" {
			continue
		}
		vol, err := s.store.FindVolume(*f.VolumeID)
		if err != nil {
			// The volume is gone, so the copy cannot exist any more.
			_ = s.store.MarkSnapshotFileMissing(f.ID)
			continue
		}
		if err := engine.DeleteFile(ctx, VolumeConfig(vol), snap.Filename); err != nil {
			return fmt.Errorf("delete snapshot file from volume %s: %w", vol.Name, err)
		}
	}
	if err := s.store.DeleteSnapshotRow(snap.OrganizationID, snap.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

// OpenSnapshotFile opens the first available stored copy of a snapshot for
// streaming to the client.
func (s *Service) OpenSnapshotFile(ctx context.Context, orgID, id string) (io.ReadCloser, *model.Snapshot, error) {
	snap, err := s.store.GetSnapshot(orgID, id)
	if err != nil {
		return nil, nil, err
	}
	for _, f := range snap.Files {
		if f.VolumeID == nil || !f.FileExists || f.Status != "completed" {
			continue
		}
		vol, err := s.store.FindVolume(*f.VolumeID)
		if err != nil {
			continue
		}
		reader, err := engine.OpenReader(ctx, VolumeConfig(vol), snap.Filename)
		if err == nil {
			return reader, snap, nil
		}
	}
	return nil, nil, ErrNoFile
}
