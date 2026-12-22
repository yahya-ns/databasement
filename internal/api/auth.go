package api

import (
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"databasement/internal/auth"
	"databasement/internal/cryptox"
	"databasement/internal/model"
)

var errUnauthenticated = errors.New("unauthenticated")

// principal is the authenticated caller resolved from a session cookie or an
// API bearer token.
type principal struct {
	User         *model.User
	OrgID        string
	OrgName      string
	Role         string
	IsSuperAdmin bool
	Abilities    map[string]bool
	AbilityList  []string
	Memberships  []model.Membership
	ViaCookie    bool
	SessionHash  string
}

// Can reports whether the caller holds an ability. Super admins hold all.
func (p *principal) Can(ability string) bool {
	if p == nil {
		return false
	}
	return p.IsSuperAdmin || p.Abilities[ability]
}

func (s *Server) authenticate(r *http.Request) (*principal, error) {
	if raw := bearerToken(r); raw != "" {
		hash := cryptox.HashToken(raw)
		userID, orgID, err := s.deps.Store.FindAPIToken(hash)
		if err != nil {
			return nil, errUnauthenticated
		}
		return s.buildPrincipal(userID, orgID, false, "")
	}
	cookie, err := r.Cookie(auth.SessionCookie)
	if err != nil || cookie.Value == "" {
		return nil, errUnauthenticated
	}
	hash := cryptox.HashToken(cookie.Value)
	userID, orgID, expiresAt, err := s.deps.Store.GetSession(hash)
	if err != nil {
		return nil, errUnauthenticated
	}
	if exp := model.ParseTime(expiresAt); !exp.IsZero() && exp.Before(time.Now().UTC()) {
		_ = s.deps.Store.DeleteSession(hash)
		return nil, errUnauthenticated
	}
	return s.buildPrincipal(userID, orgID, true, hash)
}

func (s *Server) buildPrincipal(userID int64, requestedOrg sql.NullString, viaCookie bool, sessionHash string) (*principal, error) {
	memberships, err := s.deps.Store.ListMembershipsForUser(userID)
	if err != nil || len(memberships) == 0 {
		return nil, errUnauthenticated
	}
	chosen := memberships[0]
	if requestedOrg.Valid {
		for _, m := range memberships {
			if m.OrganizationID == requestedOrg.String {
				chosen = m
				break
			}
		}
	}
	user, err := s.deps.Store.GetUserInOrg(userID, chosen.OrganizationID)
	if err != nil {
		return nil, errUnauthenticated
	}
	abilityList, err := s.deps.Store.EffectiveAbilities(chosen.OrganizationID, userID, user.Role, user.IsSuperAdmin)
	if err != nil {
		return nil, errUnauthenticated
	}
	set := make(map[string]bool, len(abilityList))
	for _, a := range abilityList {
		set[a] = true
	}
	return &principal{
		User:         user,
		OrgID:        chosen.OrganizationID,
		OrgName:      chosen.OrganizationName,
		Role:         chosen.Role,
		IsSuperAdmin: user.IsSuperAdmin,
		Abilities:    set,
		AbilityList:  abilityList,
		Memberships:  memberships,
		ViaCookie:    viaCookie,
		SessionHash:  sessionHash,
	}, nil
}

// authed resolves the caller and rejects cross-site state-changing requests
// made with cookie authentication (the SPA always sends X-Requested-With).
func (s *Server) authed(next func(http.ResponseWriter, *http.Request, *principal)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(r)
		if err != nil {
			unauthorized(w)
			return
		}
		if p.ViaCookie && r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if !strings.EqualFold(r.Header.Get("X-Requested-With"), "XMLHttpRequest") {
				writeError(w, 419, "Missing X-Requested-With header.")
				return
			}
		}
		next(w, r, p)
	}
}

// ability wraps a handler behind authentication and an ability check.
func (s *Server) ability(ability string, next func(http.ResponseWriter, *http.Request, *principal)) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, p *principal) {
		if !p.Can(ability) {
			forbidden(w)
			return
		}
		next(w, r, p)
	})
}

// superAdmin wraps a handler behind authentication and a super-admin check
// for global settings that no role ability grants.
func (s *Server) superAdmin(next func(http.ResponseWriter, *http.Request, *principal)) http.HandlerFunc {
	return s.authed(func(w http.ResponseWriter, r *http.Request, p *principal) {
		if !p.IsSuperAdmin {
			forbidden(w)
			return
		}
		next(w, r, p)
	})
}

// userView is the safe user shape sent to the SPA. Abilities are effective in
// the current organization; DirectAbilities are grants stored on the user.
type userView struct {
	ID              int64    `json:"id"`
	Name            string   `json:"name"`
	Email           string   `json:"email"`
	EmailVerifiedAt *string  `json:"email_verified_at"`
	IsSuperAdmin    bool     `json:"is_super_admin"`
	Locale          string   `json:"locale"`
	Role            string   `json:"role"`
	Abilities       []string `json:"abilities"`
	DirectAbilities []string `json:"direct_abilities"`
}

func makeUserView(u *model.User, abilities, directAbilities []string) userView {
	if abilities == nil {
		abilities = []string{}
	}
	if directAbilities == nil {
		directAbilities = []string{}
	}
	var verifiedAt *string
	if u.EmailVerifiedAt != "" {
		value := u.EmailVerifiedAt
		verifiedAt = &value
	}
	return userView{
		ID:              u.ID,
		Name:            u.Name,
		Email:           u.Email,
		EmailVerifiedAt: verifiedAt,
		IsSuperAdmin:    u.IsSuperAdmin,
		Locale:          u.Locale,
		Role:            u.Role,
		Abilities:       abilities,
		DirectAbilities: directAbilities,
	}
}

// userViewFor resolves a user's effective and direct abilities in one org.
func (s *Server) userViewFor(orgID string, u *model.User) (userView, error) {
	effective, err := s.deps.Store.EffectiveAbilities(orgID, u.ID, u.Role, u.IsSuperAdmin)
	if err != nil {
		return userView{}, err
	}
	direct, err := s.deps.Store.DirectAbilities(orgID, u.ID)
	if err != nil {
		return userView{}, err
	}
	return makeUserView(u, effective, direct), nil
}

// authState is the session bootstrap payload the SPA fetches on load.
type authState struct {
	SetupRequired           bool               `json:"setup_required"`
	User                    *userView          `json:"user"`
	Memberships             []model.Membership `json:"memberships"`
	CurrentOrganizationID   string             `json:"current_organization_id"`
	CurrentOrganizationName string             `json:"current_organization_name"`
	Abilities               []string           `json:"abilities"`
	Version                 string             `json:"version"`
}

func (s *Server) buildState(p *principal, setupRequired bool) authState {
	state := authState{
		SetupRequired: setupRequired,
		Memberships:   []model.Membership{},
		Abilities:     []string{},
		Version:       s.deps.Version,
	}
	if p != nil {
		direct, err := s.deps.Store.DirectAbilities(p.OrgID, p.User.ID)
		if err != nil {
			direct = []string{}
		}
		view := makeUserView(p.User, p.AbilityList, direct)
		view.Role = p.Role
		state.User = &view
		state.Memberships = p.Memberships
		state.CurrentOrganizationID = p.OrgID
		state.CurrentOrganizationName = p.OrgName
		state.Abilities = p.AbilityList
		if state.Abilities == nil {
			state.Abilities = []string{}
		}
	}
	return state
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, raw string) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    raw,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(auth.SessionTTL.Seconds()),
		Expires:  time.Now().Add(auth.SessionTTL),
	})
}

func clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
		Expires:  time.Unix(0, 0),
	})
}

// startSession creates a session row and sets the session cookie.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, userID int64, orgID string) error {
	raw, hash, err := auth.NewSessionToken()
	if err != nil {
		return err
	}
	expires := time.Now().UTC().Add(auth.SessionTTL).Format(model.TimeFormat)
	if err := s.deps.Store.CreateSession(hash, userID, orgID, expires); err != nil {
		return err
	}
	setSessionCookie(w, r, raw)
	return nil
}
