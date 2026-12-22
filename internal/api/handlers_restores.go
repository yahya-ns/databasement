package api

import (
	"net/http"
	"strconv"
	"strings"

	"databasement/internal/model"
	"databasement/internal/store"
)

func (s *Server) handleListRestores(w http.ResponseWriter, r *http.Request, p *principal) {
	q := r.URL.Query()
	filter := store.RestoreFilter{
		Status: strings.TrimSpace(q.Get("status")),
		Search: strings.TrimSpace(q.Get("search")),
	}
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			filter.Limit = n
		}
	}
	restores, err := s.deps.Store.ListRestores(p.OrgID, filter)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restores": restores})
}

func (s *Server) handleGetRestore(w http.ResponseWriter, r *http.Request, p *principal) {
	restore, err := s.deps.Store.GetRestore(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restore": restore})
}

func (s *Server) handleCreateRestore(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		SnapshotID         string               `json:"snapshot_id"`
		TargetServerID     string               `json:"target_server_id"`
		TargetDatabaseName string               `json:"target_database_name"`
		SchemaName         string               `json:"schema_name"`
		Options            model.RestoreOptions `json:"options"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	targetDB := strings.TrimSpace(in.TargetDatabaseName)
	if targetDB == "" {
		targetDB = strings.TrimSpace(in.SchemaName)
	}
	job, err := s.deps.Jobs.CreateRestoreJobWithOptions(
		p.OrgID,
		strings.TrimSpace(in.SnapshotID),
		strings.TrimSpace(in.TargetServerID),
		targetDB,
		&p.User.ID,
		in.Options,
	)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	hydrateJob(job)
	var restore *model.Restore
	if found, ferr := s.deps.Store.FindRestoreByJobID(p.OrgID, job.ID); ferr == nil {
		restore = found
	}
	writeJSON(w, http.StatusCreated, map[string]any{"job": job, "restore": restore})
}

func (s *Server) handleCancelRestore(w http.ResponseWriter, r *http.Request, p *principal) {
	restore, err := s.deps.Store.GetRestore(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if restore.JobID == nil || *restore.JobID == "" {
		writeValidation(w, "This restore has no linked job.")
		return
	}
	job, err := s.deps.Store.GetJob(p.OrgID, *restore.JobID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if !job.IsInProgress() {
		writeValidation(w, "This restore is no longer active.")
		return
	}
	if _, err := s.deps.Store.CancelJob(job.ID); err != nil {
		s.writeErr(w, err)
		return
	}
	s.deps.Jobs.CancelLocal(job.ID)
	updated, err := s.deps.Store.GetRestore(p.OrgID, restore.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restore": updated})
}

func (s *Server) handlePreviewRestore(w http.ResponseWriter, r *http.Request, p *principal) {
	q := r.URL.Query()
	options := model.RestoreOptions{
		OwnerUser: strings.TrimSpace(q.Get("owner_user")),
	}
	for key, target := range map[string]*bool{
		"force_database":   &options.ForceDatabase,
		"parallel_restore": &options.ParallelRestore,
	} {
		if raw := strings.TrimSpace(q.Get(key)); raw != "" {
			parsed, err := strconv.ParseBool(raw)
			if err != nil {
				writeValidation(w, "The "+key+" option must be true or false.")
				return
			}
			*target = parsed
		}
	}
	targetDB := strings.TrimSpace(q.Get("target_database_name"))
	if targetDB == "" {
		targetDB = strings.TrimSpace(q.Get("schema_name"))
	}
	preview, err := s.deps.Jobs.PreviewRestore(
		p.OrgID,
		strings.TrimSpace(q.Get("snapshot_id")),
		strings.TrimSpace(q.Get("target_server_id")),
		targetDB,
		options,
	)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"preview": preview})
}
