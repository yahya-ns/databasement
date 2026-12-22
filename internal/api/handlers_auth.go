package api

import (
	"database/sql"
	"net/http"
	"regexp"
	"strings"

	"databasement/internal/auth"
	"databasement/internal/cryptox"
	"databasement/internal/store"
)

var emailPattern = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

func validEmail(email string) bool {
	return emailPattern.MatchString(strings.TrimSpace(email))
}

// handleAuthState is the bootstrap endpoint the SPA calls on load. It also
// accepts optional credentials so a stale cookie simply yields a logged-out
// state instead of an error.
func (s *Server) handleAuthState(w http.ResponseWriter, r *http.Request) {
	unverified, _ := s.deps.Store.CountUsers()
	setupRequired := unverified == 0
	p, err := s.authenticate(r)
	if err == nil {
		state := s.buildState(p, false)
		writeJSON(w, http.StatusOK, state)
		return
	}
	writeJSON(w, http.StatusOK, s.buildState(nil, setupRequired))
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	count, err := s.deps.Store.CountUsers()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if count > 0 {
		writeError(w, http.StatusForbidden, "Setup has already been completed.")
		return
	}
	var in struct {
		Name             string `json:"name"`
		Email            string `json:"email"`
		Password         string `json:"password"`
		OrganizationName string `json:"organization_name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Email = auth.NormalizeEmail(in.Email)
	in.OrganizationName = strings.TrimSpace(in.OrganizationName)
	if in.Name == "" {
		writeValidation(w, "The name field is required.")
		return
	}
	if !validEmail(in.Email) {
		writeValidation(w, "Enter a valid email address.")
		return
	}
	if in.OrganizationName == "" {
		in.OrganizationName = "My Organization"
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeValidation(w, err.Error())
		return
	}
	user, org, err := s.deps.Store.CreateFirstUser(in.Name, in.Email, hash, in.OrganizationName)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			writeError(w, http.StatusConflict, "Setup has already been completed.")
			return
		}
		s.writeErr(w, err)
		return
	}
	if err := s.startSession(w, r, user.ID, org.ID); err != nil {
		s.writeErr(w, err)
		return
	}
	p, err := s.buildPrincipal(user.ID, nullString(org.ID), true, "")
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, s.buildState(p, false))
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	user, err := s.deps.Store.GetUserByEmail(auth.NormalizeEmail(in.Email))
	if err != nil || !auth.CheckPassword(user.PasswordHash, in.Password) {
		writeValidation(w, "These credentials do not match our records.")
		return
	}
	orgID, err := s.deps.Store.DefaultOrgForUser(user.ID)
	if err != nil {
		writeError(w, http.StatusForbidden, "This account does not belong to any organization.")
		return
	}
	if err := s.startSession(w, r, user.ID, orgID); err != nil {
		s.writeErr(w, err)
		return
	}
	p, err := s.authenticate(r)
	if err != nil {
		// The cookie was set on the ResponseWriter; build the principal from
		// the freshly created session directly instead of re-reading the request.
		p, err = s.buildPrincipal(user.ID, nullString(orgID), true, "")
		if err != nil {
			s.writeErr(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, s.buildState(p, false))
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(auth.SessionCookie); err == nil && cookie.Value != "" {
		_ = s.deps.Store.DeleteSession(cryptox.HashToken(cookie.Value))
	}
	clearSessionCookie(w, r)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleProfile(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	in.Email = auth.NormalizeEmail(in.Email)
	if in.Name == "" {
		writeValidation(w, "The name field is required.")
		return
	}
	if !validEmail(in.Email) {
		writeValidation(w, "Enter a valid email address.")
		return
	}
	if other, err := s.deps.Store.GetUserByEmail(in.Email); err == nil && other.ID != p.User.ID {
		writeValidation(w, "The email has already been taken.")
		return
	} else if err != nil && !store.IsNotFound(err) {
		s.writeErr(w, err)
		return
	}
	oldEmail := p.User.Email
	if err := s.deps.Store.UpdateUserFields(p.User.ID, in.Name, in.Email); err != nil {
		s.writeErr(w, err)
		return
	}
	if !strings.EqualFold(oldEmail, in.Email) {
		if updated, err := s.deps.Store.GetUserByID(p.User.ID); err == nil {
			s.notifyVerificationEmail(r, updated)
		}
	}
	refreshed, err := s.buildPrincipal(p.User.ID, nullString(p.OrgID), p.ViaCookie, p.SessionHash)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.buildState(refreshed, false))
}

func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		CurrentPassword      string `json:"current_password"`
		Password             string `json:"password"`
		PasswordConfirmation string `json:"password_confirmation"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if !auth.CheckPassword(p.User.PasswordHash, in.CurrentPassword) {
		writeValidation(w, "The provided password does not match your current password.")
		return
	}
	if in.Password != in.PasswordConfirmation {
		writeValidation(w, "The password confirmation does not match.")
		return
	}
	hash, err := auth.HashPassword(in.Password)
	if err != nil {
		writeValidation(w, err.Error())
		return
	}
	if err := s.deps.Store.UpdateUserPassword(p.User.ID, hash); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleSwitchOrganization(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		OrganizationID string `json:"organization_id"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	if !p.ViaCookie || p.SessionHash == "" {
		writeValidation(w, "Organizations can only be switched from a browser session.")
		return
	}
	found := false
	for _, m := range p.Memberships {
		if m.OrganizationID == in.OrganizationID {
			found = true
			break
		}
	}
	if !found {
		writeValidation(w, "You do not belong to that organization.")
		return
	}
	if err := s.deps.Store.UpdateSessionOrganization(p.SessionHash, in.OrganizationID); err != nil {
		s.writeErr(w, err)
		return
	}
	refreshed, err := s.buildPrincipal(p.User.ID, nullString(in.OrganizationID), true, p.SessionHash)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.buildState(refreshed, false))
}

// ---- Personal API tokens ----

func (s *Server) handleListTokens(w http.ResponseWriter, r *http.Request, p *principal) {
	tokens, err := s.deps.Store.ListAPITokens(p.User.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": tokens})
}

func (s *Server) handleCreateToken(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		Name string `json:"name"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		writeValidation(w, "The name field is required.")
		return
	}
	raw, err := cryptox.RandomToken(32)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	raw = "dsm_" + raw
	id, err := s.deps.Store.CreateAPIToken(p.User.ID, p.OrgID, in.Name, cryptox.HashToken(raw))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": in.Name, "token": raw})
}

func (s *Server) handleDeleteToken(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deps.Store.DeleteAPIToken(p.User.ID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func nullString(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}
