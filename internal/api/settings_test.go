package api_test

import (
	"bytes"
	"net/http"
	"path/filepath"
	"testing"

	"databasement/internal/cryptox"
	"databasement/internal/store"
)

func environmentValue(t *testing.T, rows []any, env string) string {
	t.Helper()
	for _, row := range rows {
		obj, ok := row.(map[string]any)
		if !ok {
			continue
		}
		if fieldStr(obj, "env") == env {
			return fieldStr(obj, "value")
		}
	}
	t.Fatalf("missing environment row %q in %v", env, rows)
	return ""
}

func TestApplicationSettingsPersistenceAndAuthorization(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()

	viewer := e.createUser(admin, map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	_ = viewer
	orgAdmin := e.createUser(admin, map[string]any{
		"name": "Org Admin", "email": "orgadmin@example.com", "role": "admin",
		"password": "password123", "password_confirmation": "password123",
	})
	if orgAdmin["is_super_admin"] != false {
		t.Fatalf("org admin must not be super admin: %v", orgAdmin)
	}
	viewerClient, _ := e.login("viewer@example.com", "password123")
	orgAdminClient, _ := e.login("orgadmin@example.com", "password123")

	// Reading requires authentication.
	st, raw, _ := e.do(newJarClient(), http.MethodGet, "/api/v1/settings/application", nil, nil)
	requireStatus(t, st, http.StatusUnauthorized, raw)

	// Every member can read the settings and the read-only environment rows.
	st, raw, _ = e.do(viewerClient, http.MethodGet, "/api/v1/settings/application", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	body := decodeObj(t, raw)
	settings := fieldObj(t, body, "settings")
	if settings["adminer_enabled"] != true {
		t.Fatalf("adminer_enabled should default to true: %v", settings)
	}
	if fieldObj(t, body, "can")["manage"] != false {
		t.Fatalf("viewer must not be able to manage application settings: %v", body["can"])
	}
	envRows := fieldArr(t, body, "environment")
	if got := environmentValue(t, envRows, "DATABASEMENT_DATA_DIR"); got != e.dir {
		t.Fatalf("DATABASEMENT_DATA_DIR = %q, want %q", got, e.dir)
	}
	if got := environmentValue(t, envRows, "DATABASEMENT_WORKERS"); got != "1" {
		t.Fatalf("DATABASEMENT_WORKERS = %q, want 1", got)
	}
	if got := environmentValue(t, envRows, "DATABASEMENT_DEBUG"); got != "false" {
		t.Fatalf("DATABASEMENT_DEBUG = %q, want false", got)
	}

	// Only super admins may update: both a viewer and an org admin are denied.
	st, raw, _ = e.do(viewerClient, http.MethodPut, "/api/v1/settings/application", map[string]any{
		"adminer_enabled": false,
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(orgAdminClient, http.MethodPut, "/api/v1/settings/application", map[string]any{
		"adminer_enabled": false,
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Validation on the update payload.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/settings/application", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// A super admin can change the setting.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/settings/application", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldObj(t, decodeObj(t, raw), "can")["manage"] != true {
		t.Fatalf("super admin should be able to manage application settings")
	}
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/settings/application", map[string]any{
		"adminer_enabled": false,
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	updated := decodeObj(t, raw)
	if fieldObj(t, updated, "settings")["adminer_enabled"] != false {
		t.Fatalf("adminer_enabled was not updated: %v", updated)
	}
	st, raw, _ = e.do(viewerClient, http.MethodGet, "/api/v1/settings/application", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldObj(t, decodeObj(t, raw), "settings")["adminer_enabled"] != false {
		t.Fatalf("updated setting not visible to other members")
	}

	// The setting is stored in SQLite and survives reopening the database.
	cipher, err := cryptox.NewCipher(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	reopened, err := store.Open(filepath.Join(e.dir, "test.db"), cipher)
	if err != nil {
		t.Fatalf("reopen store: %v", err)
	}
	defer reopened.Close()
	persisted, err := reopened.ApplicationSettings()
	if err != nil {
		t.Fatalf("read application settings: %v", err)
	}
	if persisted.AdminerEnabled {
		t.Fatalf("adminer_enabled should stay false after reopening the store")
	}
}
