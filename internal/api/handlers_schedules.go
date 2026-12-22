package api

import (
	"net/http"
	"strings"

	"github.com/robfig/cron/v3"

	"databasement/internal/jobs"
	"databasement/internal/model"
	"databasement/internal/store"
)

type scheduleInput struct {
	Name       string   `json:"name"`
	Expression string   `json:"expression"`
	BackupIDs  []string `json:"backup_ids"`
}

type scheduleBackupView struct {
	ID                     string   `json:"id"`
	ServerID               string   `json:"server_id"`
	ServerName             string   `json:"server_name"`
	DatabaseType           string   `json:"database_type"`
	BackupScheduleID       *string  `json:"backup_schedule_id"`
	DatabaseSelectionMode  string   `json:"database_selection_mode"`
	DatabaseNames          []string `json:"database_names"`
	DatabaseIncludePattern string   `json:"database_include_pattern"`
}

func (s *Server) validateScheduleInput(orgID string, in *scheduleInput) (string, string, []string, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return "", "", nil, &jobs.ValidationError{Message: "The name field is required."}
	}
	expr := strings.TrimSpace(in.Expression)
	if expr == "" {
		return "", "", nil, &jobs.ValidationError{Message: "The cron expression field is required."}
	}
	if _, err := cron.ParseStandard(expr); err != nil {
		return "", "", nil, &jobs.ValidationError{Message: "The cron expression is invalid: " + err.Error()}
	}
	ids := cleanStrings(in.BackupIDs)
	for _, id := range ids {
		if _, err := s.deps.Store.GetBackup(orgID, id); err != nil {
			if store.IsNotFound(err) {
				return "", "", nil, &jobs.ValidationError{Message: "One or more selected backup configurations do not exist."}
			}
			return "", "", nil, err
		}
	}
	return name, expr, ids, nil
}

// syncScheduleBackups attaches the wanted backups to the schedule and detaches
// backups that are no longer part of it.
func (s *Server) syncScheduleBackups(orgID, scheduleID string, want []string) error {
	wantSet := map[string]bool{}
	for _, id := range want {
		wantSet[id] = true
	}
	current, err := s.deps.Store.BackupsBySchedule(scheduleID)
	if err != nil {
		return err
	}
	currentSet := map[string]bool{}
	for i := range current {
		b := &current[i]
		if b.OrganizationID != orgID {
			continue
		}
		currentSet[b.ID] = true
		if wantSet[b.ID] {
			continue
		}
		if b.BackupScheduleID == nil {
			continue
		}
		b.BackupScheduleID = nil
		if err := s.deps.Store.UpdateBackup(b, b.VolumeIDs()); err != nil {
			return err
		}
	}
	for _, id := range want {
		if currentSet[id] {
			continue
		}
		b, err := s.deps.Store.GetBackup(orgID, id)
		if err != nil {
			return err
		}
		sid := scheduleID
		b.BackupScheduleID = &sid
		if err := s.deps.Store.UpdateBackup(b, b.VolumeIDs()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) handleListSchedules(w http.ResponseWriter, r *http.Request, p *principal) {
	schedules, err := s.deps.Store.ListSchedules(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if schedules == nil {
		schedules = []model.Schedule{}
	}
	servers, err := s.deps.Store.ListServers(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	backups := []scheduleBackupView{}
	for i := range servers {
		srv := &servers[i]
		if srv.Backup == nil {
			continue
		}
		backups = append(backups, scheduleBackupView{
			ID:                     srv.Backup.ID,
			ServerID:               srv.ID,
			ServerName:             srv.Name,
			DatabaseType:           srv.DatabaseType,
			BackupScheduleID:       srv.Backup.BackupScheduleID,
			DatabaseSelectionMode:  srv.Backup.DatabaseSelectionMode,
			DatabaseNames:          srv.Backup.DatabaseNames,
			DatabaseIncludePattern: srv.Backup.DatabaseIncludePattern,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedules": schedules, "backups": backups})
}

func (s *Server) handleCreateSchedule(w http.ResponseWriter, r *http.Request, p *principal) {
	var in scheduleInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	name, expr, ids, err := s.validateScheduleInput(p.OrgID, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	sc := &model.Schedule{OrganizationID: p.OrgID, Name: name, Expression: expr}
	if err := s.deps.Store.CreateSchedule(sc); err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.syncScheduleBackups(p.OrgID, sc.ID, ids); err != nil {
		s.writeErr(w, err)
		return
	}
	created, err := s.deps.Store.GetSchedule(p.OrgID, sc.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"schedule": created})
}

func (s *Server) handleUpdateSchedule(w http.ResponseWriter, r *http.Request, p *principal) {
	existing, err := s.deps.Store.GetSchedule(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	var in scheduleInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	name, expr, ids, err := s.validateScheduleInput(p.OrgID, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	existing.Name = name
	existing.Expression = expr
	if err := s.deps.Store.UpdateSchedule(existing); err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.syncScheduleBackups(p.OrgID, existing.ID, ids); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetSchedule(p.OrgID, existing.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"schedule": updated})
}

func (s *Server) handleDeleteSchedule(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deps.Store.DeleteSchedule(p.OrgID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
