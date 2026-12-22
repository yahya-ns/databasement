package api

import (
	"net/http"

	"databasement/internal/model"
	"databasement/internal/store"
)

func (s *Server) handleDashboard(w http.ResponseWriter, r *http.Request, p *principal) {
	stats, chart, snaps, recentJobs, err := s.deps.Store.Dashboard(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if chart == nil {
		chart = []store.DailyPoint{}
	}
	if snaps == nil {
		snaps = []model.Snapshot{}
	}
	if recentJobs == nil {
		recentJobs = []model.Job{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"stats":            stats,
		"chart":            chart,
		"recent_snapshots": snaps,
		"recent_jobs":      recentJobs,
	})
}
