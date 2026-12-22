package api_test

import (
	"net/http"
	"testing"

	"databasement/internal/model"
)

func roleByName(t *testing.T, roles []any, name string) map[string]any {
	t.Helper()
	for _, item := range roles {
		role := item.(map[string]any)
		if fieldStr(role, "name") == name {
			return role
		}
	}
	t.Fatalf("role %q not found in %v", name, roles)
	return nil
}

func TestRolesAndDirectAbilities(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()

	viewer := e.createUser(admin, map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	viewerID := fieldInt(viewer, "id")
	viewerClient, _ := e.login("viewer@example.com", "password123")

	// Role and ability catalogue are viewable by every member; mutations are
	// reserved for super admins.
	st, raw, _ := e.do(viewerClient, http.MethodGet, "/api/v1/roles", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	roles := fieldArr(t, decodeObj(t, raw), "roles")
	if len(roles) != len(model.RoleOrder) {
		t.Fatalf("expected %d seeded roles, got %d", len(model.RoleOrder), len(roles))
	}
	if fieldObj(t, decodeObj(t, raw), "can")["manage"] != false {
		t.Fatalf("non-super-admin must not manage roles: %s", raw)
	}
	st, raw, _ = e.do(viewerClient, http.MethodGet, "/api/v1/abilities", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(fieldArr(t, decodeObj(t, raw), "abilities")) != len(model.Abilities) {
		t.Fatalf("ability catalogue incomplete: %s", raw)
	}
	st, raw, _ = e.do(viewerClient, http.MethodPost, "/api/v1/roles", map[string]any{
		"label": "Sneaky", "abilities": []string{},
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	viewerBuiltInID := fieldInt(roleByName(t, roles, "viewer"), "id")
	st, raw, _ = e.do(viewerClient, http.MethodPut, "/api/v1/roles/"+itoa(viewerBuiltInID), map[string]any{
		"label": "Sneaky", "abilities": []string{"manage-users"},
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewerClient, http.MethodDelete, "/api/v1/roles/"+itoa(viewerBuiltInID), nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Built-in roles can be edited but never deleted.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/roles/"+itoa(viewerBuiltInID), nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/roles/"+itoa(viewerBuiltInID), map[string]any{
		"label": "Read Only", "abilities": []string{},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "role"), "label") != "Read Only" {
		t.Fatalf("built-in role label not updated: %s", raw)
	}

	// Custom role validation and creation.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/roles", map[string]any{
		"label": "Snapshot Auditor", "abilities": []string{"delete-snapshots", "bogus"},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/roles", map[string]any{
		"label": "Snapshot Auditor", "abilities": []string{"delete-snapshots"},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	role := fieldObj(t, decodeObj(t, raw), "role")
	roleID := fieldInt(role, "id")
	if fieldStr(role, "name") != "snapshot-auditor" || role["built_in"] != false {
		t.Fatalf("unexpected custom role: %v", role)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/roles", map[string]any{
		"label": "Snapshot Auditor", "abilities": []string{"delete-snapshots"},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "role"), "name") != "snapshot-auditor-2" {
		t.Fatalf("duplicate role label should get a unique name: %s", raw)
	}

	// Assign the custom role; it grants delete-snapshots immediately.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(viewerID), map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "snapshot-auditor",
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(viewerClient, http.MethodDelete, "/api/v1/snapshots/nope", nil, xhr())
	requireStatus(t, st, http.StatusNotFound, raw)
	st, raw, _ = e.do(viewerClient, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Nope", "type": "local", "config": map[string]any{"path": e.dir},
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Editing role abilities applies immediately to existing sessions.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/roles/"+itoa(roleID), map[string]any{
		"label": "Volume Manager", "abilities": []string{"manage-volumes"},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(viewerClient, http.MethodDelete, "/api/v1/snapshots/nope", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewerClient, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Direct", "type": "local", "config": map[string]any{"path": e.dir},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)

	// Direct abilities are additive and only manage-users can set them.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(viewerID), map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "snapshot-auditor",
		"abilities": []string{"delete-snapshots"},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	updated := fieldObj(t, decodeObj(t, raw), "user")
	if len(fieldArr(t, updated, "direct_abilities")) != 1 {
		t.Fatalf("direct abilities not stored: %v", updated)
	}
	st, raw, _ = e.do(viewerClient, http.MethodDelete, "/api/v1/snapshots/nope", nil, xhr())
	requireStatus(t, st, http.StatusNotFound, raw)
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(viewerID), map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "snapshot-auditor",
		"abilities": []string{"not-an-ability"},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(viewerID), map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "snapshot-auditor",
		"abilities": []string{},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(viewerClient, http.MethodDelete, "/api/v1/snapshots/nope", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Rolled back role still grants ability because the user still holds it.
	if got := e.createUser(admin, map[string]any{
		"name": "Direct", "email": "direct@example.com", "role": "snapshot-auditor-2",
		"abilities": []string{"run-backups"},
		"password":  "password123", "password_confirmation": "password123",
	}); len(fieldArr(t, got, "direct_abilities")) != 1 {
		t.Fatalf("direct abilities not applied on create: %v", got)
	}

	// A role in use cannot be deleted; an unused one can.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/roles/"+itoa(roleID), nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(viewerID), map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/roles/"+itoa(roleID), nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)

	// Invitations keep the custom role and direct abilities until accepted.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "Invited", "email": "invited@example.com", "role": "snapshot-auditor-2",
		"abilities": []string{"operate-restores"},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	token := invitationTokenFromURL(t, fieldStr(decodeObj(t, raw), "invitation_url"))
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/invitation", map[string]any{
		"token": token, "password": "invitepass123", "password_confirmation": "invitepass123",
	}, nil)
	requireStatus(t, st, http.StatusOK, raw)
	acceptedAbilities := fieldArr(t, decodeObj(t, raw), "abilities")
	if !containsString(acceptedAbilities, "delete-snapshots") || !containsString(acceptedAbilities, "operate-restores") {
		t.Fatalf("accepted invitation missing abilities: %v", acceptedAbilities)
	}
}

func containsString(items []any, want string) bool {
	for _, item := range items {
		if s, ok := item.(string); ok && s == want {
			return true
		}
	}
	return false
}
