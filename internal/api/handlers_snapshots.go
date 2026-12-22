package api

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"databasement/internal/jobs"
	"databasement/internal/model"
	"databasement/internal/store"
)

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request, p *principal) {
	q := r.URL.Query()
	filter := store.SnapshotFilter{
		ServerID: strings.TrimSpace(q.Get("server_id")),
		Search:   strings.TrimSpace(q.Get("search")),
	}
	if raw := strings.TrimSpace(q.Get("file_missing")); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			writeValidation(w, "The file_missing filter must be true or false.")
			return
		}
		filter.FileMissing = &parsed
	}
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			filter.Limit = n
		}
	}
	snaps, err := s.deps.Store.ListSnapshots(p.OrgID, filter)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if snaps == nil {
		snaps = []model.Snapshot{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshots": snaps})
}

func (s *Server) handleGetSnapshot(w http.ResponseWriter, r *http.Request, p *principal) {
	snap, err := s.deps.Store.GetSnapshot(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshot": snap})
}

func (s *Server) handleDeleteSnapshot(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		KeepFiles bool `json:"keep_files"`
	}
	if r.Body != nil && r.ContentLength != 0 {
		if err := decodeJSON(r, &in); err != nil {
			writeValidation(w, "Invalid request body.")
			return
		}
	}
	if err := s.deps.Jobs.RequestSnapshotDeletion(p.OrgID, r.PathValue("id"), in.KeepFiles); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleBulkDeleteSnapshots(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		IDs         []string `json:"ids"`
		AllMatching bool     `json:"all_matching"`
		KeepFiles   bool     `json:"keep_files"`
		ServerID    string   `json:"server_id"`
		Search      string   `json:"search"`
		FileMissing *bool    `json:"file_missing"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if !in.AllMatching {
		if len(in.IDs) == 0 {
			writeValidation(w, "Select at least one snapshot to delete.")
			return
		}
		if len(in.IDs) > 1000 {
			writeValidation(w, "At most 1000 snapshots can be deleted at once.")
			return
		}
		for _, id := range in.IDs {
			if strings.TrimSpace(id) == "" {
				writeValidation(w, "Snapshot ids must be non-empty strings.")
				return
			}
		}
	}
	queued, err := s.deps.Jobs.DispatchSnapshotDeletion(p.OrgID, jobs.SnapshotDeletionRequest{
		IDs:         in.IDs,
		AllMatching: in.AllMatching,
		Filter: store.SnapshotFilter{
			ServerID:    strings.TrimSpace(in.ServerID),
			Search:      strings.TrimSpace(in.Search),
			FileMissing: in.FileMissing,
		},
		KeepFiles: in.KeepFiles,
	})
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]int{"queued": queued})
}

func (s *Server) handleSnapshotComment(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	var in struct {
		Comment string `json:"comment"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	snap, err := s.deps.Store.GetSnapshot(p.OrgID, id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.UpdateSnapshotComment(p.OrgID, id, strings.TrimSpace(in.Comment)); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetSnapshot(p.OrgID, snap.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshot": updated})
}

func (s *Server) handleSnapshotLock(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	var in struct {
		Locked bool `json:"locked"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	snap, err := s.deps.Store.GetSnapshot(p.OrgID, id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.SetSnapshotLocked(p.OrgID, id, in.Locked); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetSnapshot(p.OrgID, snap.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snapshot": updated})
}

func (s *Server) handleSnapshotDownload(w http.ResponseWriter, r *http.Request, p *principal) {
	reader, snap, err := s.deps.Jobs.OpenSnapshotFile(r.Context(), p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	defer reader.Close()
	filename := snap.Filename
	if filename == "" {
		filename = "snapshot"
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
	if snap.FileSize > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(snap.FileSize, 10))
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, reader)
	}
}

func (s *Server) handleSnapshotRestore(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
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
		r.PathValue("id"),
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
	writeJSON(w, http.StatusCreated, map[string]any{"job": job})
}

func (s *Server) handleVerifySnapshotFiles(w http.ResponseWriter, r *http.Request, p *principal) {
	result, err := s.deps.Jobs.VerifySnapshotFiles(r.Context(), p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": result})
}
