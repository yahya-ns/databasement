package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"databasement/internal/model"
	"databasement/internal/store"
)

type roleView struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	BuiltIn     bool     `json:"built_in"`
	Abilities   []string `json:"abilities"`
	MemberCount int      `json:"member_count"`
}

func makeRoleView(r *model.Role) roleView {
	abilities := append([]string{}, r.Abilities...)
	return roleView{
		ID:          r.ID,
		Name:        r.Name,
		Label:       r.Label,
		BuiltIn:     r.BuiltIn,
		Abilities:   abilities,
		MemberCount: r.MemberCount,
	}
}

// normalizeAbilities validates a submitted ability list against the catalogue.
func normalizeAbilities(abilities []string) ([]string, bool) {
	out := []string{}
	seen := map[string]bool{}
	for _, raw := range abilities {
		ability := strings.TrimSpace(raw)
		if !model.ValidAbility(ability) {
			return nil, false
		}
		if !seen[ability] {
			seen[ability] = true
			out = append(out, ability)
		}
	}
	return out, true
}

func (s *Server) writeRoles(w http.ResponseWriter, p *principal) {
	roles, err := s.deps.Store.ListRoles()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	views := make([]roleView, 0, len(roles))
	for i := range roles {
		views = append(views, makeRoleView(&roles[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"roles":     views,
		"abilities": model.Abilities,
		"can":       map[string]bool{"manage": p.IsSuperAdmin},
	})
}

func (s *Server) handleListRoles(w http.ResponseWriter, r *http.Request, p *principal) {
	s.writeRoles(w, p)
}

func (s *Server) handleListAbilities(w http.ResponseWriter, r *http.Request, p *principal) {
	writeJSON(w, http.StatusOK, map[string]any{"abilities": model.Abilities})
}

func decodeRoleInput(r *http.Request) (label string, abilities []string, ok bool) {
	var in struct {
		Label     string   `json:"label"`
		Title     string   `json:"title"`
		Abilities []string `json:"abilities"`
	}
	if err := decodeJSON(r, &in); err != nil {
		return "", nil, false
	}
	label = strings.TrimSpace(in.Label)
	if label == "" {
		label = strings.TrimSpace(in.Title)
	}
	if label == "" || utf8.RuneCountInString(label) > 100 {
		return "", nil, false
	}
	normalized, valid := normalizeAbilities(in.Abilities)
	if !valid {
		return "", nil, false
	}
	return label, normalized, true
}

func (s *Server) handleCreateRole(w http.ResponseWriter, r *http.Request, p *principal) {
	label, abilities, ok := decodeRoleInput(r)
	if !ok {
		writeValidation(w, "Enter a role name (max 100 characters) and valid abilities.")
		return
	}
	role, err := s.deps.Store.CreateRole(label, abilities)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"role": makeRoleView(role)})
}

func (s *Server) handleUpdateRole(w http.ResponseWriter, r *http.Request, p *principal) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	label, abilities, ok := decodeRoleInput(r)
	if !ok {
		writeValidation(w, "Enter a role name (max 100 characters) and valid abilities.")
		return
	}
	if err := s.deps.Store.UpdateRole(id, label, abilities); err != nil {
		s.writeErr(w, err)
		return
	}
	role, err := s.deps.Store.GetRole(id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"role": makeRoleView(role)})
}

func (s *Server) handleDeleteRole(w http.ResponseWriter, r *http.Request, p *principal) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if err := s.deps.Store.DeleteRole(id); err != nil {
		switch {
		case errors.Is(err, store.ErrRoleBuiltIn):
			writeValidation(w, "Built-in roles cannot be deleted.")
		case errors.Is(err, store.ErrRoleInUse):
			writeValidation(w, "This role is still assigned to users. Give them another role before deleting it.")
		default:
			s.writeErr(w, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
