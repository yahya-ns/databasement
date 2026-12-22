package api_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"databasement/internal/api"
	"databasement/internal/model"
)

func invitationTokenFromURL(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse invitation url %q: %v", raw, err)
	}
	if !strings.HasSuffix(u.Path, "/accept-invitation") {
		t.Fatalf("invitation link should point to /accept-invitation, got %q", raw)
	}
	token := u.Query().Get("token")
	if token == "" {
		t.Fatalf("invitation link missing token: %q", raw)
	}
	return token
}

func TestInvitationFlow(t *testing.T) {
	capture := &mailCapture{}
	e := newTestEnvWith(t, func(d *api.Deps) {
		d.AppURL = "https://app.example.com"
		d.SendMail = capture.send
	})
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")

	// Creating a user without a password sends an invitation instead.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "Invited User", "email": "invitee@example.com", "role": "operator",
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), "token_hash") || strings.Contains(string(raw), "password_hash") {
		t.Fatalf("invitation response leaked secrets: %s", raw)
	}
	body := decodeObj(t, raw)
	invView := fieldObj(t, body, "invitation")
	if fieldStr(invView, "email") != "invitee@example.com" || fieldStr(invView, "role") != "operator" || fieldStr(invView, "status") != "pending" {
		t.Fatalf("unexpected invitation payload: %v", invView)
	}
	if body["email_sent"] != true || capture.count() != 1 {
		t.Fatalf("invitation email should be sent: body=%v mails=%d", body, capture.count())
	}
	mail := capture.last(t)
	if len(mail.To) != 1 || mail.To[0] != "invitee@example.com" || !strings.Contains(mail.HTML, "/accept-invitation?token=") {
		t.Fatalf("unexpected invitation email: %+v", mail)
	}
	token := invitationTokenFromURL(t, fieldStr(body, "invitation_url"))

	// The public preview returns the invited identity, no secrets.
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/auth/invitation?token="+url.QueryEscape(token), nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	preview := decodeObj(t, raw)
	if fieldStr(preview, "name") != "Invited User" || fieldStr(preview, "email") != "invitee@example.com" {
		t.Fatalf("unexpected invitation preview: %v", preview)
	}
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/auth/invitation?token=nope", nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)

	// No account exists until the invitation is accepted.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email": "invitee@example.com", "password": "password123",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Mismatched or short passwords do not consume the token.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": token, "password": "newpassword123", "password_confirmation": "different123",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": token, "password": "short", "password_confirmation": "short",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Accepting creates the account with the invited role, signs in and opens the app.
	inviteeClient := newJarClient()
	st, raw, _ = e.do(inviteeClient, http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": token, "password": "invitepass123", "password_confirmation": "invitepass123",
	}, nil)
	requireStatus(t, st, http.StatusOK, raw)
	accepted := decodeObj(t, raw)
	user := fieldObj(t, accepted, "user")
	if fieldStr(user, "email") != "invitee@example.com" || fieldStr(user, "role") != "operator" {
		t.Fatalf("unexpected accepted user: %v", user)
	}
	if fieldStr(accepted, "current_organization_id") != orgID || user["email_verified_at"] == nil {
		t.Fatalf("accepted user should be signed into the inviting org and verified: %v", accepted)
	}
	abilities := fieldArr(t, accepted, "abilities")
	foundRun := false
	for _, a := range abilities {
		if a == "run-backups" {
			foundRun = true
		}
	}
	if !foundRun {
		t.Fatalf("operator invitation should grant operator abilities: %v", abilities)
	}

	st, raw, _ = e.do(inviteeClient, http.MethodGet, "/api/v1/auth/state", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "user"), "email") != "invitee@example.com" {
		t.Fatalf("accepted invitation session should stay signed in: %s", raw)
	}

	// A token is single use.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": token, "password": "otherpassword123", "password_confirmation": "otherpassword123",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/auth/invitation?token="+url.QueryEscape(token), nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)

	// The new account can log in with the chosen password.
	e.login("invitee@example.com", "invitepass123")

	// The email is now taken; accepted invitations are listed as accepted.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "Dup", "email": "invitee@example.com", "role": "viewer",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/invitations", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	list := fieldArr(t, decodeObj(t, raw), "invitations")
	if len(list) != 1 || fieldStr(list[0].(map[string]any), "status") != "accepted" {
		t.Fatalf("expected one accepted invitation: %v", list)
	}
}

func invitationTokenFromMail(t *testing.T, body string) string {
	t.Helper()
	re := regexp.MustCompile(`https://app\.example\.com/accept-invitation\?token=[^"<]+`)
	link := strings.ReplaceAll(re.FindString(body), "&amp;", "&")
	if link == "" {
		t.Fatalf("no invitation link in email:\n%s", body)
	}
	return invitationTokenFromURL(t, link)
}

func TestInvitationManagementAndPermissions(t *testing.T) {
	capture := &mailCapture{}
	e := newTestEnvWith(t, func(d *api.Deps) {
		d.AppURL = "https://app.example.com"
		d.SendMail = capture.send
	})
	admin, _ := e.setupAdmin()
	e.createUser(admin, map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	e.createUser(admin, map[string]any{
		"name": "Org Admin", "email": "orgadmin@example.com", "role": "admin",
		"password": "password123", "password_confirmation": "password123",
	})
	viewer, _ := e.login("viewer@example.com", "password123")
	orgAdmin, _ := e.login("orgadmin@example.com", "password123")

	// Reading invitations requires auth; mutations require manage-users.
	st, raw, _ := e.do(newJarClient(), http.MethodGet, "/api/v1/invitations", nil, nil)
	requireStatus(t, st, http.StatusUnauthorized, raw)
	st, raw, _ = e.do(viewer, http.MethodGet, "/api/v1/invitations", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/invitations", map[string]any{
		"name": "X", "email": "x@example.com", "role": "viewer",
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "X", "email": "x@example.com", "role": "viewer",
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/invitations/any/resend", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewer, http.MethodDelete, "/api/v1/invitations/any", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Validation on invitation creation.
	for _, payload := range []map[string]any{
		{"name": "", "email": "a@example.com", "role": "viewer"},
		{"name": "A", "email": "not-an-email", "role": "viewer"},
		{"name": "A", "email": "a@example.com", "role": "owner"},
	} {
		st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/invitations", payload, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// A non-super-admin cannot grant super admin through an invitation.
	st, raw, _ = e.do(orgAdmin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "Not Super", "email": "notsuper@example.com", "role": "admin", "is_super_admin": true,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	inv := fieldObj(t, decodeObj(t, raw), "invitation")
	if inv["is_super_admin"] != false {
		t.Fatalf("non-super-admin must not invite a super admin: %v", inv)
	}
	invID := fieldStr(inv, "id")
	oldToken := invitationTokenFromURL(t, fieldStr(decodeObj(t, raw), "invitation_url"))

	// Duplicate pending invitations for the same email are rejected.
	st, raw, _ = e.do(orgAdmin, http.MethodPost, "/api/v1/invitations", map[string]any{
		"name": "Not Super", "email": "notsuper@example.com", "role": "viewer",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	if !strings.Contains(string(raw), "already pending") {
		t.Fatalf("expected duplicate pending message: %s", raw)
	}

	// A super admin can invite a super admin.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/invitations", map[string]any{
		"name": "Root Two", "email": "root2@example.com", "role": "admin", "is_super_admin": true,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	superInv := fieldObj(t, decodeObj(t, raw), "invitation")
	if superInv["is_super_admin"] != true {
		t.Fatalf("super admin should be able to invite a super admin: %v", superInv)
	}
	rootToken := invitationTokenFromMail(t, capture.last(t).HTML)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": rootToken, "password": "rootpass123", "password_confirmation": "rootpass123",
	}, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldObj(t, decodeObj(t, raw), "user")["is_super_admin"] != true {
		t.Fatalf("accepted super admin invitation should create a super admin: %s", raw)
	}

	// Resend rotates the token; the old token stops working.
	sentBefore := capture.count()
	st, raw, _ = e.do(orgAdmin, http.MethodPost, "/api/v1/invitations/"+invID+"/resend", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if capture.count() != sentBefore+1 {
		t.Fatalf("resend should send another email")
	}
	newToken := invitationTokenFromMail(t, capture.last(t).HTML)
	if oldToken == newToken {
		t.Fatalf("resend should rotate the token")
	}
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/auth/invitation?token="+url.QueryEscape(oldToken), nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/auth/invitation?token="+url.QueryEscape(newToken), nil, nil)
	requireStatus(t, st, http.StatusOK, raw)

	// Cancelling removes the invitation and invalidates its token.
	st, raw, _ = e.do(orgAdmin, http.MethodDelete, "/api/v1/invitations/"+invID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(orgAdmin, http.MethodDelete, "/api/v1/invitations/"+invID, nil, xhr())
	requireStatus(t, st, http.StatusNotFound, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": newToken, "password": "finalpass123", "password_confirmation": "finalpass123",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Expired invitations cannot be previewed or accepted, and can be resent.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/invitations", map[string]any{
		"name": "Late", "email": "late@example.com", "role": "viewer",
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	late := fieldObj(t, decodeObj(t, raw), "invitation")
	lateToken := invitationTokenFromMail(t, capture.last(t).HTML)
	if _, err := e.st.DB().Exec(`UPDATE invitations SET expires_at = ? WHERE id = ?`, model.Now(), fieldStr(late, "id")); err != nil {
		t.Fatalf("expire invitation: %v", err)
	}
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/auth/invitation?token="+url.QueryEscape(lateToken), nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": lateToken, "password": "latepass123", "password_confirmation": "latepass123",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/invitations/"+fieldStr(late, "id")+"/resend", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/auth/invitation?token="+url.QueryEscape(invitationTokenFromMail(t, capture.last(t).HTML)), nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
}
