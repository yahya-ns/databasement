package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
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
	Logs         []model.LogEntry           `json:"logs"`
	DurationMs   int64                      `json:"duration_ms"`
	BackupResult *engine.BackupResult       `json:"backup_result,omitempty"`
	Databases    []string                   `json:"databases,omitempty"`
	Files        []engine.CleanupFileResult `json:"files,omitempty"`
}

// AgentFail is reported by an agent when a job fails, with any partial result.
type AgentFail struct {
	ErrorMessage string                     `json:"error_message"`
	Logs         []model.LogEntry           `json:"logs"`
	DurationMs   int64                      `json:"duration_ms"`
	Files        []engine.CleanupFileResult `json:"files,omitempty"`
}

// advertisedAgentJobKinds picks the supported job kinds an agent advertises
// at claim. A nil list means an older agent that predates runner advertising,
// which only receives backup and discovery jobs.
func advertisedAgentJobKinds(jobTypes []string) []string {
	if jobTypes == nil {
		return append([]string(nil), model.LegacyAgentJobKinds...)
	}
	supported := map[string]bool{
		model.JobKindBackup:   true,
		model.JobKindDiscover: true,
		model.JobKindRestore:  true,
		model.JobKindCleanup:  true,
	}
	seen := map[string]bool{}
	out := []string{}
	for _, kind := range jobTypes {
		if supported[kind] && !seen[kind] {
			seen[kind] = true
			out = append(out, kind)
		}
	}
	return out
}

// ClaimAgentJob leases the next pending job for an agent and builds its work
// order. Jobs whose work order cannot be built are marked failed immediately.
func (s *Service) ClaimAgentJob(agent *model.Agent, jobTypes []string) (*AgentClaim, error) {
	kinds := advertisedAgentJobKinds(jobTypes)
	if len(kinds) == 0 {
		return nil, nil
	}
	for i := 0; i < 5; i++ {
		job, err := s.store.ClaimNextAgentJob(agent.ID, AgentLeaseSeconds, kinds)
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
		case model.JobKindCleanup:
			wo, err = s.BuildCleanupWorkOrder(job)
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
	case model.JobKindCleanup:
		if err := s.applyCleanupOutcomes(job, in.Files, "The agent did not report on this file."); err != nil {
			return err
		}
		return s.store.MarkJobCompleted(job.ID, logs, in.DurationMs)
	default:
		return validationf("unsupported agent job kind: %s", job.Kind)
	}
}

// ReportAgentDiscoveredDatabases records discovery results reported through
// the dedicated endpoint kept for protocol compatibility.
func (s *Service) ReportAgentDiscoveredDatabases(agent *model.Agent, jobID string, databases []string) error {
	job, err := s.verifyAgentJob(agent, jobID)
	if err != nil {
		return err
	}
	if job.Kind != model.JobKindDiscover {
		return validationf("This endpoint is only for discovery jobs.")
	}
	return s.AckAgentJob(agent, jobID, AgentAck{Databases: databases})
}

// applyCleanupOutcomes records the per-copy results reported by the agent,
// removes the copies whose file is gone, and deletes the snapshot once none
// is left. Copies the agent did not report keep the snapshot with an error.
func (s *Service) applyCleanupOutcomes(job *model.Job, reported []engine.CleanupFileResult, unreportedError string) error {
	if job.SnapshotID == "" {
		return nil
	}
	snap, err := s.store.FindSnapshot(job.SnapshotID)
	if err != nil {
		if store.IsNotFound(err) {
			return nil
		}
		return err
	}
	var payload CleanupJobPayload
	if job.Payload != "" {
		_ = json.Unmarshal([]byte(job.Payload), &payload)
	}
	outcomes := make(map[string]string, len(payload.Files))
	for _, file := range payload.Files {
		outcomes[file.ID] = unreportedError
	}
	for _, result := range reported {
		if _, ok := outcomes[result.ID]; ok {
			outcomes[result.ID] = result.Error
		}
	}
	for fileID, message := range outcomes {
		if message == "" {
			if err := s.store.DeleteSnapshotFileRow(fileID); err != nil {
				return err
			}
		} else if err := s.store.SetSnapshotFileError(fileID, message); err != nil {
			return err
		}
	}
	snap, err = s.store.FindSnapshot(job.SnapshotID)
	if err != nil {
		if store.IsNotFound(err) {
			return nil
		}
		return err
	}
	for _, file := range snap.Files {
		if file.Status == "completed" {
			return s.store.SetSnapshotsDeleting([]string{snap.ID}, false)
		}
	}
	if err := s.store.DeleteSnapshotRow(snap.OrganizationID, snap.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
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
func (s *Service) FailAgentJob(agent *model.Agent, jobID string, in AgentFail) error {
	job, err := s.verifyAgentJob(agent, jobID)
	if err != nil {
		return err
	}
	if job.Status != model.JobRunning {
		return nil
	}
	message := in.ErrorMessage
	logs := in.Logs
	if message == "" {
		message = "Agent reported failure"
	}
	if logs == nil {
		logs = []model.LogEntry{}
	}
	logs = append(logs, model.LogEntry{Time: model.Now(), Level: "error", Message: message})
	if err := s.store.MarkJobFailed(job.ID, message, logs, in.DurationMs); err != nil {
		return err
	}
	if job.Kind == model.JobKindCleanup {
		if err := s.applyCleanupOutcomes(job, in.Files, message); err != nil {
			return err
		}
		return nil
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
