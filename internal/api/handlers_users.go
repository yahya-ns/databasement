package api

import (
	"net/http"
	"strconv"
	"strings"

	"databasement/internal/auth"
	"databasement/internal/model"
	"databasement/internal/store"
)

type roleView struct {
	Name      string   `json:"name"`
	Label     string   `json:"label"`
	Abilities []string `json:"abilities"`
}

func roleViews() []roleView {
	out := make([]roleView, 0, len(model.RoleOrder))
	for _, name := range model.RoleOrder {
		abilities := append([]string{}, model.RoleAbilities[name]...)
		out = append(out, roleView{Name: name, Label: model.RoleLabel(name), Abilities: abilities})
	}
	return out
}

func (s *Server) handleListUsers(w http.ResponseWriter, r *http.Request, p *principal) {
	users, err := s.deps.Store.ListUsers(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	views := make([]userView, 0, len(users))
	for i := range users {
		views = append(views, makeUserView(&users[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"users":     views,
		"roles":     roleViews(),
		"abilities": model.Abilities,
	})
}

func (s *Server) handleCreateUser(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		Name                 string `json:"name"`
		Email                string `json:"email"`
		Password             string `json:"password"`
		PasswordConfirmation string `json:"password_confirmation"`
		Role                 string `json:"role"`
		IsSuperAdmin         *bool  `json:"is_super_admin"`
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
	email := auth.NormalizeEmail(in.Email)
	if !validEmail(email) {
		writeValidation(w, "Enter a valid email address.")
		return
	}
	if other, err := s.deps.Store.GetUserByEmail(email); err == nil && other != nil {
		writeValidation(w, "The email has already been taken.")
		return
	} else if err != nil && !store.IsNotFound(err) {
		s.writeErr(w, err)
		return
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = "viewer"
	}
	if !model.ValidRole(role) {
		writeValidation(w, "The selected role is invalid.")
		return
	}
	superAdmin := p.IsSuperAdmin && in.IsSuperAdmin != nil && *in.IsSuperAdmin
	if in.Password == "" && in.PasswordConfirmation == "" {
		s.respondWithInvitation(w, r, p, name, email, role, superAdmin)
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
	created, err := s.deps.Store.CreateUser(name, email, hash, superAdmin, p.OrgID, role)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.notifyVerificationEmail(r, created)
	writeJSON(w, http.StatusCreated, map[string]any{"user": makeUserView(created)})
}

func (s *Server) handleUpdateUser(w http.ResponseWriter, r *http.Request, p *principal) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	target, err := s.deps.Store.GetUserInOrg(id, p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if target.IsSuperAdmin && !p.IsSuperAdmin {
		forbidden(w)
		return
	}
	var in struct {
		Name                 string `json:"name"`
		Email                string `json:"email"`
		Role                 string `json:"role"`
		Password             string `json:"password"`
		PasswordConfirmation string `json:"password_confirmation"`
		IsSuperAdmin         *bool  `json:"is_super_admin"`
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
	email := auth.NormalizeEmail(in.Email)
	if !validEmail(email) {
		writeValidation(w, "Enter a valid email address.")
		return
	}
	if other, err := s.deps.Store.GetUserByEmail(email); err == nil && other != nil && other.ID != target.ID {
		writeValidation(w, "The email has already been taken.")
		return
	} else if err != nil && !store.IsNotFound(err) {
		s.writeErr(w, err)
		return
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = target.Role
	}
	if !model.ValidRole(role) {
		writeValidation(w, "The selected role is invalid.")
		return
	}
	wantSuper := target.IsSuperAdmin
	if p.IsSuperAdmin && in.IsSuperAdmin != nil {
		wantSuper = *in.IsSuperAdmin
	}
	if target.IsSuperAdmin && !wantSuper {
		count, err := s.deps.Store.CountSuperAdmins()
		if err != nil {
			s.writeErr(w, err)
			return
		}
		if count <= 1 {
			writeValidation(w, "At least one super admin must remain.")
			return
		}
	}
	var passwordHash string
	if in.Password != "" {
		if in.Password != in.PasswordConfirmation {
			writeValidation(w, "The password confirmation does not match.")
			return
		}
		hash, err := auth.HashPassword(in.Password)
		if err != nil {
			writeValidation(w, err.Error())
			return
		}
		passwordHash = hash
	}
	if err := s.deps.Store.UpdateUserFields(target.ID, name, email); err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.UpdateMembershipRole(p.OrgID, target.ID, role); err != nil {
		s.writeErr(w, err)
		return
	}
	if wantSuper != target.IsSuperAdmin {
		if err := s.deps.Store.SetSuperAdmin(target.ID, wantSuper); err != nil {
			s.writeErr(w, err)
			return
		}
	}
	if passwordHash != "" {
		if err := s.deps.Store.UpdateUserPassword(target.ID, passwordHash); err != nil {
			s.writeErr(w, err)
			return
		}
	}
	if !strings.EqualFold(target.Email, email) {
		updated := *target
		updated.Email = email
		updated.EmailVerifiedAt = ""
		s.notifyVerificationEmail(r, &updated)
	}
	updated, err := s.deps.Store.GetUserInOrg(target.ID, p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": makeUserView(updated)})
}

func (s *Server) handleDeleteUser(w http.ResponseWriter, r *http.Request, p *principal) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusNotFound, "Not found.")
		return
	}
	if id == p.User.ID {
		writeValidation(w, "You cannot delete your own account.")
		return
	}
	target, err := s.deps.Store.GetUserInOrg(id, p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if target.IsSuperAdmin {
		if !p.IsSuperAdmin {
			forbidden(w)
			return
		}
		count, err := s.deps.Store.CountSuperAdmins()
		if err != nil {
			s.writeErr(w, err)
			return
		}
		if count <= 1 {
			writeValidation(w, "At least one super admin must remain.")
			return
		}
	}
	if err := s.deps.Store.DeleteUser(target.ID); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
