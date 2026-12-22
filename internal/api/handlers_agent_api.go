package api

import (
	"net/http"
	"strings"

	"databasement/internal/cryptox"
	"databasement/internal/jobs"
	"databasement/internal/model"
)

// agentFromRequest resolves the calling agent from its bearer token.
func (s *Server) agentFromRequest(r *http.Request) (*model.Agent, bool) {
	raw := bearerToken(r)
	if raw == "" {
		return nil, false
	}
	agent, err := s.deps.Store.GetAgentByTokenHash(cryptox.HashToken(raw))
	if err != nil {
		return nil, false
	}
	return agent, true
}

func (s *Server) handleAgentHeartbeat(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.agentFromRequest(r)
	if !ok {
		unauthorized(w)
		return
	}
	var in struct {
		Version    string `json:"version"`
		CommitHash string `json:"commit_hash"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	version := strings.TrimSpace(in.Version)
	if version == "" {
		version = strings.TrimSpace(r.Header.Get("X-Databasement-Version"))
	}
	commit := strings.TrimSpace(in.CommitHash)
	if commit == "" {
		commit = strings.TrimSpace(r.Header.Get("X-Databasement-Commit"))
	}
	if err := s.deps.Store.HeartbeatAgent(agent.ID, version, commit); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAgentClaim(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.agentFromRequest(r)
	if !ok {
		unauthorized(w)
		return
	}
	claim, err := s.deps.Jobs.ClaimAgentJob(agent)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": claim})
}

func (s *Server) handleAgentJobHeartbeat(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.agentFromRequest(r)
	if !ok {
		unauthorized(w)
		return
	}
	if err := s.deps.Jobs.HeartbeatAgentJob(agent, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAgentJobAck(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.agentFromRequest(r)
	if !ok {
		unauthorized(w)
		return
	}
	var in jobs.AgentAck
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if err := s.deps.Jobs.AckAgentJob(agent, r.PathValue("id"), in); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAgentJobFail(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.agentFromRequest(r)
	if !ok {
		unauthorized(w)
		return
	}
	var in struct {
		ErrorMessage string           `json:"error_message"`
		Logs         []model.LogEntry `json:"logs"`
		DurationMs   int64            `json:"duration_ms"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if err := s.deps.Jobs.FailAgentJob(agent, r.PathValue("id"), in.ErrorMessage, in.Logs, in.DurationMs); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
