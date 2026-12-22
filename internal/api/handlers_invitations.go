package api

import (
	"errors"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"databasement/internal/auth"
	"databasement/internal/cryptox"
	"databasement/internal/model"
	"databasement/internal/store"
)

const invitationTTL = 7 * 24 * time.Hour

type invitationView struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	Email           string  `json:"email"`
	Role            string  `json:"role"`
	IsSuperAdmin    bool    `json:"is_super_admin"`
	ExpiresAt       string  `json:"expires_at"`
	AcceptedAt      *string `json:"accepted_at"`
	InvitedByUserID *int64  `json:"invited_by_user_id"`
	CreatedAt       string  `json:"created_at"`
	Status          string  `json:"status"`
}

func invitationStatus(inv *model.Invitation) string {
	if inv.AcceptedAt != "" {
		return "accepted"
	}
	if exp := model.ParseTime(inv.ExpiresAt); !exp.IsZero() && !exp.After(time.Now().UTC()) {
		return "expired"
	}
	return "pending"
}

func makeInvitationView(inv *model.Invitation) invitationView {
	view := invitationView{
		ID:              inv.ID,
		Name:            inv.Name,
		Email:           inv.Email,
		Role:            inv.Role,
		IsSuperAdmin:    inv.IsSuperAdmin,
		ExpiresAt:       inv.ExpiresAt,
		InvitedByUserID: inv.InvitedByUserID,
		CreatedAt:       inv.CreatedAt,
		Status:          invitationStatus(inv),
	}
	if inv.AcceptedAt != "" {
		accepted := inv.AcceptedAt
		view.AcceptedAt = &accepted
	}
	return view
}

func (s *Server) invitationURL(r *http.Request, rawToken string) string {
	return s.authBaseURL(r) + "/accept-invitation?token=" + url.QueryEscape(rawToken)
}

func (s *Server) sendInvitationEmail(r *http.Request, inv *model.Invitation, rawToken, orgName string) error {
	link := s.invitationURL(r, rawToken)
	if orgName == "" {
		orgName = "Databasement"
	}
	body := `<!doctype html><html><body>` +
		`<p>Hello ` + html.EscapeString(inv.Name) + `,</p>` +
		`<p>You have been invited to join <strong>` + html.EscapeString(orgName) + `</strong> on Databasement.</p>` +
		`<p><a href="` + html.EscapeString(link) + `">Accept invitation</a></p>` +
		`<p>This invitation link will expire in 7 days.</p>` +
		`<p>If you were not expecting this invitation, you can ignore this email.</p>` +
		`</body></html>`
	return s.sendAuthMail(r.Context(), inv.Email, "You've been invited to join "+orgName, body)
}

func (s *Server) respondWithInvitation(w http.ResponseWriter, r *http.Request, p *principal, name, email, role string, abilities []string, isSuperAdmin bool) {
	raw, hash, err := auth.NewToken()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	inv, err := s.deps.Store.CreateInvitation(p.OrgID, name, email, role, abilities, isSuperAdmin, hash, time.Now().UTC().Add(invitationTTL), p.User.ID)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrEmailTaken):
			writeValidation(w, "The email has already been taken.")
		case errors.Is(err, store.ErrInvitationPending):
			writeValidation(w, "An invitation for this email address is already pending.")
		default:
			s.writeErr(w, err)
		}
		return
	}
	orgName := ""
	if org, err := s.deps.Store.GetOrganization(p.OrgID); err == nil && org != nil {
		orgName = org.Name
	}
	emailSent := true
	if err := s.sendInvitationEmail(r, inv, raw, orgName); err != nil {
		s.deps.Logger.Printf("auth: send invitation email for invitation %s: %v", inv.ID, err)
		emailSent = false
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"invitation":     makeInvitationView(inv),
		"invitation_url": s.invitationURL(r, raw),
		"email_sent":     emailSent,
	})
}

func (s *Server) handleListInvitations(w http.ResponseWriter, r *http.Request, p *principal) {
	invs, err := s.deps.Store.ListInvitations(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	views := make([]invitationView, 0, len(invs))
	for i := range invs {
		views = append(views, makeInvitationView(&invs[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"invitations": views})
}

func (s *Server) handleCreateInvitation(w http.ResponseWriter, r *http.Request, p *principal) {
	var in struct {
		Name         string    `json:"name"`
		Email        string    `json:"email"`
		Role         string    `json:"role"`
		Abilities    *[]string `json:"abilities"`
		IsSuperAdmin *bool     `json:"is_super_admin"`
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
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = "viewer"
	}
	exists, err := s.deps.Store.RoleExists(role)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if !exists {
		writeValidation(w, "The selected role is invalid.")
		return
	}
	var directAbilities []string
	if in.Abilities != nil {
		normalized, valid := normalizeAbilities(*in.Abilities)
		if !valid {
			writeValidation(w, "One or more selected abilities are invalid.")
			return
		}
		directAbilities = normalized
	}
	superAdmin := p.IsSuperAdmin && in.IsSuperAdmin != nil && *in.IsSuperAdmin
	s.respondWithInvitation(w, r, p, name, email, role, directAbilities, superAdmin)
}

func (s *Server) handleDeleteInvitation(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deps.Store.DeleteInvitation(p.OrgID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleResendInvitation(w http.ResponseWriter, r *http.Request, p *principal) {
	raw, hash, err := auth.NewToken()
	if err != nil {
		s.writeErr(w, err)
		return
	}
	inv, err := s.deps.Store.ResendInvitation(p.OrgID, r.PathValue("id"), hash, time.Now().UTC().Add(invitationTTL))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	orgName := ""
	if org, err := s.deps.Store.GetOrganization(p.OrgID); err == nil && org != nil {
		orgName = org.Name
	}
	emailSent := true
	if err := s.sendInvitationEmail(r, inv, raw, orgName); err != nil {
		s.deps.Logger.Printf("auth: resend invitation email for invitation %s: %v", inv.ID, err)
		emailSent = false
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"invitation":     makeInvitationView(inv),
		"invitation_url": s.invitationURL(r, raw),
		"email_sent":     emailSent,
	})
}

func (s *Server) handleShowInvitation(w http.ResponseWriter, r *http.Request) {
	token := strings.TrimSpace(r.URL.Query().Get("token"))
	if token == "" {
		writeError(w, http.StatusNotFound, "This invitation link is invalid or has expired.")
		return
	}
	inv, err := s.deps.Store.GetInvitationByTokenHash(cryptox.HashToken(token))
	if err != nil {
		if store.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "This invitation link is invalid or has expired.")
			return
		}
		s.writeErr(w, err)
		return
	}
	if invitationStatus(inv) != "pending" {
		writeError(w, http.StatusNotFound, "This invitation link is invalid or has expired.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":       inv.Name,
		"email":      inv.Email,
		"expires_at": inv.ExpiresAt,
	})
}

func (s *Server) handleAcceptInvitation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token                string `json:"token"`
		Password             string `json:"password"`
		PasswordConfirmation string `json:"password_confirmation"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	token := strings.TrimSpace(in.Token)
	if token == "" {
		writeValidation(w, "This invitation link is invalid or has expired.")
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
	inv, user, err := s.deps.Store.AcceptInvitation(cryptox.HashToken(token), hash)
	if err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidToken):
			writeValidation(w, "This invitation link is invalid or has expired.")
		case errors.Is(err, store.ErrEmailTaken):
			writeValidation(w, "The email has already been taken.")
		default:
			s.writeErr(w, err)
		}
		return
	}
	if err := s.startSession(w, r, user.ID, inv.OrganizationID); err != nil {
		s.writeErr(w, err)
		return
	}
	p, err := s.buildPrincipal(user.ID, nullString(inv.OrganizationID), true, "")
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.buildState(p, false))
}
