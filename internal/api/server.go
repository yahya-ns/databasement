// Package api implements the JSON HTTP API and serves the embedded Svelte
// single-page application.
package api

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"

	"databasement/internal/cryptox"
	"databasement/internal/engine"
	"databasement/internal/jobs"
	"databasement/internal/mail"
	"databasement/internal/store"
)

// Deps are the collaborators an API server needs.
type Deps struct {
	Store   *store.Store
	Jobs    *jobs.Service
	Engine  *engine.Engine
	Cipher  *cryptox.Cipher
	Web     fs.FS
	Version string
	Commit  string
	DataDir string
	Debug   bool
	Addr    string
	DBPath  string
	AppURL  string
	Mail    mail.Config
	// SendMail overrides mail.Send (used by tests to capture emails).
	SendMail func(ctx context.Context, cfg mail.Config, msg mail.Message) error
	Workers  int
	Logger   *log.Logger
}

// Server owns the HTTP routes.
type Server struct {
	deps Deps
	mux  *http.ServeMux
}

// NewServer builds the API server and registers its routes.
func NewServer(d Deps) *Server {
	if d.Logger == nil {
		d.Logger = log.New(io.Discard, "", 0)
	}
	if d.Engine == nil {
		d.Engine = engine.New()
	}
	s := &Server{deps: d}
	s.routes()
	return s
}

// Handler returns the root HTTP handler (API plus static SPA).
func (s *Server) Handler() http.Handler {
	return s.mux
}

// writeErr maps domain errors to HTTP responses.
func (s *Server) writeErr(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		return
	case store.IsNotFound(err):
		writeError(w, http.StatusNotFound, "Not found.")
	case jobs.IsValidation(err):
		writeValidation(w, err.Error())
	case errors.Is(err, jobs.ErrLocked):
		writeValidation(w, "Locked snapshots cannot be deleted. Unlock it first.")
	case errors.Is(err, jobs.ErrJobInProgress):
		writeError(w, http.StatusConflict, "The backup of this snapshot is still in progress.")
	case errors.Is(err, jobs.ErrNoFile):
		writeValidation(w, "No snapshot file is available for this snapshot.")
	case errors.Is(err, jobs.ErrForbidden):
		writeError(w, http.StatusForbidden, "This action is unauthorized.")
	case errors.Is(err, jobs.ErrJobNotRunning):
		writeError(w, http.StatusConflict, "Job is no longer active.")
	default:
		s.deps.Logger.Printf("api: internal error: %v", err)
		writeError(w, http.StatusInternalServerError, "Something went wrong.")
	}
}

func unauthorized(w http.ResponseWriter) {
	writeError(w, http.StatusUnauthorized, "Unauthenticated.")
}

func forbidden(w http.ResponseWriter) {
	writeError(w, http.StatusForbidden, "This action is unauthorized.")
}

func badRequest(w http.ResponseWriter, message string) {
	writeError(w, http.StatusBadRequest, message)
}
