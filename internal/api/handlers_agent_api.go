package api

import (
	"net/http"
	"regexp"
	"strings"

	"databasement/internal/cryptox"
	"databasement/internal/jobs"
	"databasement/internal/model"
)

var agentCommitPattern = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

// normalizeAgentVersion records valid semver-like versions without a leading
// v (capped at 32 chars) and marks anything else as a dev build, mirroring v1.
func normalizeAgentVersion(raw string) string {
	version := strings.TrimSpace(raw)
	if version == "" {
		return ""
	}
	if len(version) > 32 || model.MinorVersion(version) == "" {
		return "dev"
	}
	return strings.TrimLeft(version, "v")
}

func normalizeAgentCommit(raw string) string {
	commit := strings.TrimSpace(raw)
	if !agentCommitPattern.MatchString(commit) {
		return ""
	}
	return strings.ToLower(commit)
}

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
	version := normalizeAgentVersion(in.Version)
	if version == "" {
		version = normalizeAgentVersion(r.Header.Get("X-Databasement-Version"))
	}
	commit := normalizeAgentCommit(in.CommitHash)
	if commit == "" {
		commit = normalizeAgentCommit(r.Header.Get("X-Databasement-Commit"))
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
	var in struct {
		JobTypes []string `json:"job_types"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	claim, err := s.deps.Jobs.ClaimAgentJob(agent, in.JobTypes)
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
	var in jobs.AgentFail
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if err := s.deps.Jobs.FailAgentJob(agent, r.PathValue("id"), in); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleAgentDiscoveredDatabases(w http.ResponseWriter, r *http.Request) {
	agent, ok := s.agentFromRequest(r)
	if !ok {
		unauthorized(w)
		return
	}
	var in struct {
		Databases []string `json:"databases"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if in.Databases == nil {
		writeValidation(w, "The databases field is required.")
		return
	}
	if err := s.deps.Jobs.ReportAgentDiscoveredDatabases(agent, r.PathValue("id"), in.Databases); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
