package api

import (
	"net/http"
	"runtime"
	"time"
)

// handleHealth reports that the server is up, including a SQLite ping. It is
// intentionally unauthenticated so container orchestrators can probe it.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	status := "ok"
	code := http.StatusOK
	dbStatus := "ok"
	if err := s.deps.Store.DB().PingContext(r.Context()); err != nil {
		status = "error"
		dbStatus = "error"
		code = http.StatusServiceUnavailable
	}
	writeJSON(w, code, map[string]any{
		"status":   status,
		"version":  s.deps.Version,
		"commit":   s.deps.Commit,
		"database": dbStatus,
		"time":     time.Now().UTC().Format(time.RFC3339),
	})
}

// handleHealthDebug reports runtime diagnostics without exposing any secrets.
func (s *Server) handleHealthDebug(w http.ResponseWriter, r *http.Request) {
	if err := s.deps.Store.DB().PingContext(r.Context()); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status":   "error",
			"version":  s.deps.Version,
			"commit":   s.deps.Commit,
			"database": "error",
		})
		return
	}
	stats, err := s.deps.Store.HealthStats()
	if err != nil {
		s.writeErr(w, err)
		return
	}

	workers := 0
	schedulerRunning := false
	if s.deps.Jobs != nil {
		workers = s.deps.Jobs.WorkerCount()
		schedulerRunning = s.deps.Jobs.SchedulerRunning()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":           "ok",
		"version":          s.deps.Version,
		"commit":           s.deps.Commit,
		"database":         "ok",
		"go_version":       runtime.Version(),
		"os":               runtime.GOOS,
		"arch":             runtime.GOARCH,
		"workers":          workers,
		"scheduler":        map[string]any{"running": schedulerRunning},
		"data_dir":         s.deps.DataDir,
		"debug":            s.deps.Debug,
		"stats":            stats,
		"organizations":    stats.Organizations,
		"users":            stats.Users,
		"database_servers": stats.Servers,
		"volumes":          stats.Volumes,
		"time":             time.Now().UTC().Format(time.RFC3339),
	})
}
