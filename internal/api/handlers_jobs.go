package api

import (
	"net/http"
	"strconv"
	"strings"

	"databasement/internal/model"
	"databasement/internal/store"
)

// hydrateJob attaches the parsed log entries to a job for API output.
func hydrateJob(j *model.Job) *model.Job {
	if j == nil {
		return nil
	}
	j.LogEntries = model.LogsFromJSON(j.Logs)
	return j
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request, p *principal) {
	q := r.URL.Query()
	filter := store.JobFilter{
		Status: strings.TrimSpace(q.Get("status")),
		Kind:   strings.TrimSpace(q.Get("kind")),
	}
	if raw := q.Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			filter.Limit = n
		}
	}
	jobList, err := s.deps.Store.ListJobs(p.OrgID, filter)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if jobList == nil {
		jobList = []model.Job{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": jobList})
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request, p *principal) {
	job, err := s.deps.Store.GetJob(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	hydrateJob(job)
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request, p *principal) {
	job, err := s.deps.Store.GetJob(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	ability := model.AbilityRunBackups
	if job.Kind == model.JobKindRestore {
		ability = model.AbilityOperateRestores
	}
	if !p.Can(ability) {
		forbidden(w)
		return
	}
	if !job.IsInProgress() {
		writeValidation(w, "This job is no longer active.")
		return
	}
	if _, err := s.deps.Store.CancelJob(job.ID); err != nil {
		s.writeErr(w, err)
		return
	}
	s.deps.Jobs.CancelLocal(job.ID)
	updated, err := s.deps.Store.GetJob(p.OrgID, job.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	hydrateJob(updated)
	writeJSON(w, http.StatusOK, map[string]any{"job": updated})
}
