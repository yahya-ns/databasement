package api

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"

	"databasement/internal/model"
)

func (s *Server) handleListSnapshots(w http.ResponseWriter, r *http.Request, p *principal) {
	q := r.URL.Query()
	limit := 100
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	snaps, err := s.deps.Store.ListSnapshots(p.OrgID, q.Get("server_id"), q.Get("search"), limit)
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
	if err := s.deps.Jobs.DeleteSnapshot(r.Context(), p.OrgID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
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
		TargetServerID     string `json:"target_server_id"`
		TargetDatabaseName string `json:"target_database_name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	job, err := s.deps.Jobs.CreateRestoreJob(
		p.OrgID,
		r.PathValue("id"),
		strings.TrimSpace(in.TargetServerID),
		strings.TrimSpace(in.TargetDatabaseName),
		&p.User.ID,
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
