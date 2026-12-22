package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"databasement/internal/engine"
	"databasement/internal/model"
	"databasement/internal/store"
)

// AgentLeaseSeconds is how long an agent owns a claimed job without a
// heartbeat before the server requeues it.
const AgentLeaseSeconds = 90

// AgentClaim is the payload returned when an agent claims a job.
type AgentClaim struct {
	ID           string            `json:"id"`
	Kind         string            `json:"kind"`
	LeaseSeconds int               `json:"lease_seconds"`
	WorkOrder    *engine.WorkOrder `json:"work_order"`
}

// AgentAck is reported by an agent when a job finishes successfully.
type AgentAck struct {
	Logs         []model.LogEntry     `json:"logs"`
	DurationMs   int64                `json:"duration_ms"`
	BackupResult *engine.BackupResult `json:"backup_result,omitempty"`
	Databases    []string             `json:"databases,omitempty"`
}

// ClaimAgentJob leases the next pending job for an agent and builds its work
// order. Jobs whose work order cannot be built are marked failed immediately.
func (s *Service) ClaimAgentJob(agent *model.Agent) (*AgentClaim, error) {
	for i := 0; i < 5; i++ {
		job, err := s.store.ClaimNextAgentJob(agent.ID, AgentLeaseSeconds)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, nil
			}
			return nil, err
		}
		var wo *engine.WorkOrder
		switch job.Kind {
		case model.JobKindBackup:
			wo, err = s.BuildBackupWorkOrder(job)
		case model.JobKindRestore:
			wo, err = s.BuildRestoreWorkOrder(job)
		case model.JobKindDiscover:
			wo, err = s.BuildDiscoverWorkOrder(job)
		default:
			err = fmt.Errorf("unsupported agent job kind: %s", job.Kind)
		}
		if err != nil {
			logs := []model.LogEntry{{Time: model.Now(), Level: "error", Message: err.Error()}}
			_ = s.store.MarkJobFailed(job.ID, err.Error(), logs, 0)
			s.notifyJobEvent(job, "failure", err, nil)
			continue
		}
		return &AgentClaim{ID: job.ID, Kind: job.Kind, LeaseSeconds: AgentLeaseSeconds, WorkOrder: wo}, nil
	}
	return nil, nil
}

// HeartbeatAgentJob extends the lease of a running agent job.
func (s *Service) HeartbeatAgentJob(agent *model.Agent, jobID string) error {
	job, err := s.verifyAgentJob(agent, jobID)
	if err != nil {
		return err
	}
	if job.Status != model.JobRunning {
		return ErrJobNotRunning
	}
	err = s.store.HeartbeatAgentJob(job.ID, agent.ID, AgentLeaseSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrJobNotRunning
	}
	return err
}

func (s *Service) verifyAgentJob(agent *model.Agent, jobID string) (*model.Job, error) {
	job, err := s.store.FindJob(jobID)
	if err != nil {
		return nil, err
	}
	if job.AgentID == nil || *job.AgentID != agent.ID {
		return nil, ErrForbidden
	}
	return job, nil
}

// AckAgentJob records the successful completion reported by an agent. For
// backup jobs it creates the snapshot and applies retention; for discovery
// jobs it spawns the per-database backup jobs for the same agent.
func (s *Service) AckAgentJob(agent *model.Agent, jobID string, in AgentAck) error {
	job, err := s.verifyAgentJob(agent, jobID)
	if err != nil {
		return err
	}
	if job.Status == model.JobCompleted || job.Status == model.JobCancelled {
		return nil
	}
	if job.Status != model.JobRunning {
		return ErrJobNotRunning
	}
	logs := in.Logs
	if logs == nil {
		logs = []model.LogEntry{}
	}
	switch job.Kind {
	case model.JobKindBackup:
		if in.BackupResult == nil {
			return validationf("backup_result is required to acknowledge a backup job")
		}
		res := in.BackupResult
		if res.Filename == "" {
			return validationf("backup_result.filename is required")
		}
		if res.DatabaseType == "" && job.DatabaseServerID != nil {
			if srv, serr := s.store.FindServer(*job.DatabaseServerID); serr == nil {
				res.DatabaseType = srv.DatabaseType
			}
		}
		snap, files := snapshotFromResult(job, res)
		if err := s.store.CompleteBackupJob(job.ID, snap, files, logs, in.DurationMs); err != nil {
			if errors.Is(err, store.ErrJobCancelled) {
				return nil
			}
			return err
		}
		if job.BackupID != nil && *job.BackupID != "" {
			s.ApplyRetention(s.backgroundContext(), *job.BackupID)
		}
		s.notifyJobEvent(job, "success", nil, snap)
		return nil
	case model.JobKindRestore:
		if err := s.store.MarkJobCompleted(job.ID, logs, in.DurationMs); err != nil {
			return err
		}
		if final, findErr := s.store.FindJob(job.ID); findErr == nil && final.Status == model.JobCompleted {
			s.notifyJobEvent(job, "success", nil, nil)
		}
		return nil
	case model.JobKindDiscover:
		return s.ackAgentDiscover(job, logs, in)
	default:
		return validationf("unsupported agent job kind: %s", job.Kind)
	}
}

func (s *Service) ackAgentDiscover(job *model.Job, logs []model.LogEntry, in AgentAck) error {
	names := filterNames(in.Databases)
	var backup *model.Backup
	if job.BackupID != nil && *job.BackupID != "" {
		b, err := s.store.FindBackup(*job.BackupID)
		if err != nil {
			return fmt.Errorf("load backup configuration: %w", err)
		}
		backup = b
	}
	if backup != nil {
		switch backup.DatabaseSelectionMode {
		case "selected":
			allowed := map[string]bool{}
			for _, n := range backup.DatabaseNames {
				allowed[n] = true
			}
			var filtered []string
			for _, n := range names {
				if allowed[n] {
					filtered = append(filtered, n)
				}
			}
			names = filtered
		case "pattern":
			filtered, err := FilterPattern(names, backup.DatabaseIncludePattern)
			if err != nil {
				return err
			}
			names = filtered
		}
	}
	if len(names) == 0 {
		msg := "No database on the server matches this backup configuration."
		logs = append(logs, model.LogEntry{Time: model.Now(), Level: "error", Message: msg})
		_ = s.store.MarkJobFailed(job.ID, msg, logs, in.DurationMs)
		return nil
	}
	logs = append(logs, model.LogEntry{
		Time:    model.Now(),
		Level:   "info",
		Message: fmt.Sprintf("Discovered %d database(s); scheduling backups", len(names)),
	})
	if err := s.store.MarkJobCompleted(job.ID, logs, in.DurationMs); err != nil {
		return err
	}
	for _, name := range names {
		child := &model.Job{
			OrganizationID:    job.OrganizationID,
			DatabaseServerID:  job.DatabaseServerID,
			BackupID:          job.BackupID,
			Kind:              model.JobKindBackup,
			TriggerSource:     job.TriggerSource,
			DatabaseName:      name,
			AgentID:           job.AgentID,
			TriggeredByUserID: job.TriggeredByUserID,
		}
		if err := s.store.CreateJob(child); err != nil {
			return fmt.Errorf("create backup job for %s: %w", name, err)
		}
	}
	return nil
}

// FailAgentJob records a failed agent job.
func (s *Service) FailAgentJob(agent *model.Agent, jobID, message string, logs []model.LogEntry, durationMs int64) error {
	job, err := s.verifyAgentJob(agent, jobID)
	if err != nil {
		return err
	}
	if job.Status != model.JobRunning {
		return nil
	}
	if message == "" {
		message = "Agent reported failure"
	}
	if logs == nil {
		logs = []model.LogEntry{}
	}
	logs = append(logs, model.LogEntry{Time: model.Now(), Level: "error", Message: message})
	if err := s.store.MarkJobFailed(job.ID, message, logs, durationMs); err != nil {
		return err
	}
	s.notifyJobEvent(job, "failure", errors.New(message), nil)
	return nil
}

// backgroundContext returns a short-lived context for post-completion work
// (retention cleanup) that should not outlive the request.
func (s *Service) backgroundContext() context.Context {
	if s.ctx != nil {
		return s.ctx
	}
	return context.Background()
}
