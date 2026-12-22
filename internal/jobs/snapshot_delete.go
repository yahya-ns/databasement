package jobs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"databasement/internal/engine"
	"databasement/internal/model"
	"databasement/internal/store"
)

// snapshotDeletionWork is one queued background snapshot deletion batch.
type snapshotDeletionWork struct {
	ids       []string
	keepFiles bool
}

// SnapshotDeletionRequest describes snapshots selected for deletion.
type SnapshotDeletionRequest struct {
	IDs         []string
	AllMatching bool
	Filter      store.SnapshotFilter
	KeepFiles   bool
}

// RequestSnapshotDeletion marks one snapshot as deleting and queues it for
// the background deletion worker. Locked snapshots and snapshots whose backup
// is still in progress are rejected; an already queued snapshot is a no-op.
func (s *Service) RequestSnapshotDeletion(orgID, id string, keepFiles bool) error {
	snap, err := s.store.GetSnapshot(orgID, id)
	if err != nil {
		return err
	}
	if snap.Locked {
		return ErrLocked
	}
	if inProgress, err := s.snapshotJobInProgress(snap); err != nil {
		return err
	} else if inProgress {
		return ErrJobInProgress
	}
	if snap.Deleting {
		return nil
	}
	if err := s.store.SetSnapshotsDeleting([]string{snap.ID}, true); err != nil {
		return err
	}
	if err := s.enqueueSnapshotDeletion([]string{snap.ID}, keepFiles); err != nil {
		_ = s.store.SetSnapshotsDeleting([]string{snap.ID}, false)
		return err
	}
	return nil
}

// DispatchSnapshotDeletion marks the deletable snapshots of an organization
// as deleting and queues them for background removal. Locked snapshots,
// snapshots already being deleted and snapshots whose backup is in progress
// are skipped. It returns the number of snapshots queued.
func (s *Service) DispatchSnapshotDeletion(orgID string, req SnapshotDeletionRequest) (int, error) {
	ids, err := s.store.ListDeletableSnapshotIDs(orgID, req.IDs, req.AllMatching, req.Filter)
	if err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	if err := s.store.SetSnapshotsDeleting(ids, true); err != nil {
		return 0, err
	}
	if err := s.enqueueSnapshotDeletion(ids, req.KeepFiles); err != nil {
		_ = s.store.SetSnapshotsDeleting(ids, false)
		return 0, err
	}
	return len(ids), nil
}

func (s *Service) enqueueSnapshotDeletion(ids []string, keepFiles bool) error {
	select {
	case s.deleteQueue <- snapshotDeletionWork{ids: ids, keepFiles: keepFiles}:
		return nil
	default:
		return fmt.Errorf("snapshot deletion queue is full")
	}
}

func (s *Service) snapshotDeletionLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case work := <-s.deleteQueue:
			for _, id := range work.ids {
				if ctx.Err() != nil {
					_ = s.store.SetSnapshotsDeleting([]string{id}, false)
					continue
				}
				s.processQueuedSnapshotDeletion(ctx, id, work.keepFiles)
			}
		}
	}
}

func (s *Service) processQueuedSnapshotDeletion(ctx context.Context, id string, keepFiles bool) {
	snap, err := s.store.FindSnapshot(id)
	if err != nil {
		if !store.IsNotFound(err) {
			s.logger.Printf("snapshots: load %s for deletion: %v", id, err)
		}
		return
	}
	if !snap.Deleting {
		return
	}
	if snap.Locked {
		_ = s.store.SetSnapshotsDeleting([]string{snap.ID}, false)
		return
	}
	if inProgress, err := s.snapshotJobInProgress(snap); err != nil || inProgress {
		_ = s.store.SetSnapshotsDeleting([]string{snap.ID}, false)
		return
	}
	if _, err := s.deleteSnapshotNow(ctx, snap, keepFiles); err != nil {
		s.logger.Printf("snapshots: delete %s (%s): %v", snap.ID, snap.DatabaseName, err)
		_ = s.store.SetSnapshotsDeleting([]string{snap.ID}, false)
	}
}

// deleteSnapshotNow removes the stored copies of a snapshot and its row when
// every completed copy is gone. A copy that cannot be removed keeps the
// snapshot, records the error on that copy and clears the deleting flag; the
// other copies are still removed so a retry only revisits the failed ones.
func (s *Service) deleteSnapshotNow(ctx context.Context, snap *model.Snapshot, keepFiles bool) (bool, error) {
	if keepFiles {
		if err := s.store.DeleteSnapshotRow(snap.OrganizationID, snap.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		return true, nil
	}
	kept := 0
	var failures []string
	var agentFiles []CleanupPayloadFile
	hasAgent := false
	agentID := ""
	serverName := ""
	if snap.DatabaseServerID != nil && *snap.DatabaseServerID != "" {
		if srv, err := s.store.FindServer(*snap.DatabaseServerID); err == nil && srv.AgentID != nil {
			hasAgent = true
			agentID = *srv.AgentID
			serverName = srv.Name
		}
	}
	for _, f := range snap.Files {
		if f.Status != "completed" {
			continue
		}
		if f.VolumeID == nil {
			if err := s.store.DeleteSnapshotFileRow(f.ID); err != nil {
				return false, err
			}
			continue
		}
		vol, err := s.store.FindVolume(*f.VolumeID)
		if err != nil {
			// The volume is gone, so the copy cannot exist any more.
			if err := s.store.DeleteSnapshotFileRow(f.ID); err != nil {
				return false, err
			}
			continue
		}
		if err := engine.DeleteFile(ctx, VolumeConfig(vol), snap.Filename); err != nil {
			if hasAgent && vol.Type != string(model.VolumeLocal) {
				// The agent may be the only one on this volume's network.
				agentFiles = append(agentFiles, CleanupPayloadFile{ID: f.ID, VolumeID: vol.ID})
				continue
			}
			if setErr := s.store.SetSnapshotFileError(f.ID, err.Error()); setErr != nil {
				return false, setErr
			}
			kept++
			failures = append(failures, fmt.Sprintf("%s: %v", vol.Name, err))
			continue
		}
		if err := s.store.DeleteSnapshotFileRow(f.ID); err != nil {
			return false, err
		}
	}
	if len(agentFiles) > 0 {
		if err := s.store.SetSnapshotsDeleting([]string{snap.ID}, true); err != nil {
			return false, err
		}
		payload, _ := json.Marshal(CleanupJobPayload{
			Filename:   snap.Filename,
			ServerName: serverName,
			Files:      agentFiles,
		})
		job := &model.Job{
			OrganizationID:   snap.OrganizationID,
			DatabaseServerID: snap.DatabaseServerID,
			Kind:             model.JobKindCleanup,
			TriggerSource:    "manual",
			DatabaseName:     snap.DatabaseName,
			AgentID:          &agentID,
			SnapshotID:       snap.ID,
			Payload:          string(payload),
		}
		if err := s.store.CreateJob(job); err != nil {
			_ = s.store.SetSnapshotsDeleting([]string{snap.ID}, false)
			return false, err
		}
		return false, nil
	}
	if kept > 0 {
		if err := s.store.SetSnapshotsDeleting([]string{snap.ID}, false); err != nil {
			return false, err
		}
		s.logger.Printf("snapshots: snapshot %s (%s) kept: %s", snap.ID, snap.DatabaseName, strings.Join(failures, "; "))
		return false, nil
	}
	if err := s.store.DeleteSnapshotRow(snap.OrganizationID, snap.ID); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	return true, nil
}

func (s *Service) snapshotJobInProgress(snap *model.Snapshot) (bool, error) {
	if snap.BackupJobID == nil || *snap.BackupJobID == "" {
		return false, nil
	}
	job, err := s.store.FindJob(*snap.BackupJobID)
	if err != nil {
		if store.IsNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return job.IsInProgress(), nil
}
