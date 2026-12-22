package api

import (
	"net/http"
	"strconv"

	"databasement/internal/model"
)

// environmentRow is one read-only environment variable shown on the
// Configuration screen.
type environmentRow struct {
	Env         string `json:"env"`
	Value       string `json:"value"`
	Description string `json:"description"`
}

func envRow(env, value, description string) environmentRow {
	if value == "" {
		value = "-"
	}
	return environmentRow{Env: env, Value: value, Description: description}
}

func (s *Server) applicationEnvironmentRows() []environmentRow {
	workers := s.deps.Workers
	if s.deps.Jobs != nil {
		workers = s.deps.Jobs.WorkerCount()
	}
	return []environmentRow{
		envRow("DATABASEMENT_DEBUG", strconv.FormatBool(s.deps.Debug), "Enable debug mode. Should be false in production."),
		envRow("DATABASEMENT_ADDR", s.deps.Addr, "HTTP listen address for the server."),
		envRow("DATABASEMENT_DATA_DIR", s.deps.DataDir, "Directory for the SQLite database, generated app key and job temp files."),
		envRow("DATABASEMENT_DB_PATH", s.deps.DBPath, "SQLite database file path."),
		envRow("DATABASEMENT_WORKERS", strconv.Itoa(workers), "Number of embedded job worker goroutines."),
	}
}

func (s *Server) writeApplicationSettings(w http.ResponseWriter, p *principal) {
	settings, err := s.deps.Store.ApplicationSettings()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"environment": s.applicationEnvironmentRows(),
		"settings":    settings,
		"can":         map[string]bool{"manage": p.IsSuperAdmin},
	})
}

func (s *Server) handleGetApplicationSettings(w http.ResponseWriter, r *http.Request, p *principal) {
	s.writeApplicationSettings(w, p)
}

func (s *Server) handleUpdateApplicationSettings(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		AdminerEnabled *bool `json:"adminer_enabled"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if in.AdminerEnabled == nil {
		writeValidation(w, "The adminer_enabled field is required.")
		return
	}
	settings := model.ApplicationSettings{AdminerEnabled: *in.AdminerEnabled}
	if err := s.deps.Store.UpdateApplicationSettings(settings); err != nil {
		s.writeErr(w, err)
		return
	}
	s.writeApplicationSettings(w, p)
}
