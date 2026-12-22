package api

import (
	"net/http"
	"strings"

	"databasement/internal/auth"
	"databasement/internal/model"
)

// agentView augments the stored agent with its derived status and version
// compatibility against the server version.
type agentView struct {
	*model.Agent
	Status        string `json:"status"`
	Online        bool   `json:"online"`
	VersionStatus string `json:"version_status"`
	VersionLabel  string `json:"version_label"`
	NeedsUpdate   bool   `json:"needs_update"`
}

func newAgentView(a *model.Agent, serverVersion string) agentView {
	return agentView{
		Agent:         a,
		Status:        a.Status(),
		Online:        a.Online(),
		VersionStatus: a.VersionStatus(serverVersion),
		VersionLabel:  a.VersionLabel(serverVersion),
		NeedsUpdate:   a.NeedsUpdate(serverVersion),
	}
}

func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request, p *principal) {
	agents, err := s.deps.Store.ListAgents(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	views := make([]agentView, 0, len(agents))
	for i := range agents {
		views = append(views, newAgentView(&agents[i], s.deps.Version))
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": views})
}

func (s *Server) handleCreateAgent(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		writeValidation(w, "The name field is required.")
		return
	}
	if len(name) > 255 {
		writeValidation(w, "The name may not be greater than 255 characters.")
		return
	}
	raw, hash, err := auth.NewToken()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	agent, err := s.deps.Store.CreateAgent(p.OrgID, name, hash)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"agent": newAgentView(agent, s.deps.Version),
		"token": raw,
	})
}

func (s *Server) handleUpdateAgent(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	existing, err := s.deps.Store.GetAgent(p.OrgID, id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		writeValidation(w, "The name field is required.")
		return
	}
	if len(name) > 255 {
		writeValidation(w, "The name may not be greater than 255 characters.")
		return
	}
	if err := s.deps.Store.RenameAgent(p.OrgID, existing.ID, name); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetAgent(p.OrgID, existing.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"agent": newAgentView(updated, s.deps.Version)})
}

func (s *Server) handleDeleteAgent(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deps.Store.DeleteAgent(p.OrgID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleRegenerateAgentToken(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	if _, err := s.deps.Store.GetAgent(p.OrgID, id); err != nil {
		s.writeErr(w, err)
		return
	}
	raw, hash, err := auth.NewToken()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.UpdateAgentToken(p.OrgID, id, hash); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": raw})
}
