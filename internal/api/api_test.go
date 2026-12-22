package api_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"databasement/internal/api"
	"databasement/internal/cryptox"
	"databasement/internal/engine"
	"databasement/internal/jobs"
	"databasement/internal/model"
	"databasement/internal/store"
	"databasement/web"
)

type testEnv struct {
	t    *testing.T
	srv  *httptest.Server
	st   *store.Store
	jobs *jobs.Service
	dir  string
}

func newTestEnv(t *testing.T) *testEnv {
	t.Helper()
	return newTestEnvWith(t, nil)
}

func newTestEnvWith(t *testing.T, configure func(*api.Deps)) *testEnv {
	t.Helper()
	dir := t.TempDir()
	cipher, err := cryptox.NewCipher(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	workDir := filepath.Join(dir, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatalf("create work dir: %v", err)
	}
	eng := engine.New()
	eng.WorkRoot = workDir
	eng.BackupEncryptionKey = "test-encryption-key"
	svc := jobs.New(st, eng, nil, 1)
	svc.PollInterval = 10 * time.Millisecond
	svc.ScheduleInterval = time.Hour
	svc.HousekeepingInterval = time.Hour
	ctx, cancel := context.WithCancel(context.Background())
	svc.Start(ctx)

	deps := api.Deps{
		Store:   st,
		Jobs:    svc,
		Engine:  eng,
		Cipher:  cipher,
		Web:     web.FS(),
		Version: "test-version",
		DataDir: dir,
		Addr:    ":2226",
		DBPath:  filepath.Join(dir, "test.db"),
		Workers: 1,
	}
	if configure != nil {
		configure(&deps)
	}
	server := api.NewServer(deps)
	ts := httptest.NewServer(server.Handler())
	t.Cleanup(func() {
		ts.Close()
		cancel()
		svc.Stop()
		_ = st.Close()
	})
	return &testEnv{t: t, srv: ts, st: st, jobs: svc, dir: dir}
}

func newJarClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, Timeout: 30 * time.Second}
}

func xhr(extra ...string) map[string]string {
	h := map[string]string{"X-Requested-With": "XMLHttpRequest"}
	for i := 0; i+1 < len(extra); i += 2 {
		h[extra[i]] = extra[i+1]
	}
	return h
}

func bearer(token string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + token}
}

func (e *testEnv) do(c *http.Client, method, path string, body any, headers map[string]string) (int, []byte, http.Header) {
	e.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("marshal body: %v", err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, e.srv.URL+path, reader)
	if err != nil {
		e.t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		e.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		e.t.Fatalf("read response: %v", err)
	}
	return resp.StatusCode, raw, resp.Header
}

func requireStatus(t *testing.T, got, want int, raw []byte) {
	t.Helper()
	if got != want {
		t.Fatalf("status %d, want %d; body: %s", got, want, string(raw))
	}
}

func decodeObj(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("decode json %q: %v", string(raw), err)
	}
	return m
}

func fieldObj(t *testing.T, m map[string]any, key string) map[string]any {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, m)
	}
	obj, ok := v.(map[string]any)
	if !ok {
		t.Fatalf("key %q: expected object, got %T (%v)", key, v, v)
	}
	return obj
}

func fieldArr(t *testing.T, m map[string]any, key string) []any {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("missing key %q in %v", key, m)
	}
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("key %q: expected array, got %T (%v)", key, v, v)
	}
	return arr
}

func fieldStr(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func fieldInt(m map[string]any, key string) int64 {
	f, _ := m[key].(float64)
	return int64(f)
}

func (e *testEnv) setupAdmin() (*http.Client, map[string]any) {
	e.t.Helper()
	c := newJarClient()
	st, raw, _ := e.do(c, http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"name":              "Admin",
		"email":             "admin@example.com",
		"password":          "password123",
		"organization_name": "Acme",
	}, nil)
	requireStatus(e.t, st, http.StatusCreated, raw)
	return c, decodeObj(e.t, raw)
}

func (e *testEnv) login(email, password string) (*http.Client, map[string]any) {
	e.t.Helper()
	c := newJarClient()
	st, raw, _ := e.do(c, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email":    email,
		"password": password,
	}, nil)
	requireStatus(e.t, st, http.StatusOK, raw)
	return c, decodeObj(e.t, raw)
}

func (e *testEnv) createVolume(c *http.Client, name, path string) map[string]any {
	e.t.Helper()
	st, raw, _ := e.do(c, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name":   name,
		"type":   "local",
		"config": map[string]any{"path": path},
	}, xhr())
	requireStatus(e.t, st, http.StatusCreated, raw)
	return fieldObj(e.t, decodeObj(e.t, raw), "volume")
}

func (e *testEnv) createUser(c *http.Client, payload map[string]any) map[string]any {
	e.t.Helper()
	st, raw, _ := e.do(c, http.MethodPost, "/api/v1/users", payload, xhr())
	requireStatus(e.t, st, http.StatusCreated, raw)
	return fieldObj(e.t, decodeObj(e.t, raw), "user")
}

func (e *testEnv) waitJob(c *http.Client, id, want string) map[string]any {
	e.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last map[string]any
	for time.Now().Before(deadline) {
		st, raw, _ := e.do(c, http.MethodGet, "/api/v1/jobs/"+id, nil, nil)
		requireStatus(e.t, st, http.StatusOK, raw)
		job := fieldObj(e.t, decodeObj(e.t, raw), "job")
		last = job
		status := fieldStr(job, "status")
		if status == want {
			return job
		}
		if status == model.JobFailed && want != model.JobFailed {
			e.t.Fatalf("job %s failed unexpectedly: %v logs=%v", id, job["error_message"], job["log_entries"])
		}
		time.Sleep(25 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for job %s to reach %q; last state: %v", id, want, last)
	return nil
}

// waitSnapshotDeleted polls until the background deletion removes the snapshot.
func (e *testEnv) waitSnapshotDeleted(c *http.Client, id string) {
	e.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		st, raw, _ := e.do(c, http.MethodGet, "/api/v1/snapshots/"+id, nil, nil)
		if st == http.StatusNotFound {
			return
		}
		if st != http.StatusOK {
			e.t.Fatalf("unexpected status while waiting for snapshot deletion: %d %s", st, raw)
		}
		time.Sleep(25 * time.Millisecond)
	}
	e.t.Fatalf("timed out waiting for snapshot %s to be deleted", id)
}

func createSQLiteDB(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT); INSERT INTO notes (body) VALUES ('hello')`); err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
}

func execSQLite(t *testing.T, path, query string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(query); err != nil {
		t.Fatalf("exec %q: %v", query, err)
	}
}

func querySQLiteInt(t *testing.T, path, query string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(query).Scan(&n); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return n
}

func sqliteServerPayload(name, dbPath, volumeID, agentID string) map[string]any {
	payload := map[string]any{
		"name":          name,
		"database_type": "sqlite",
		"host":          "",
		"port":          0,
		"username":      "",
		"password":      "",
		"description":   "test server",
		"extra_config":  map[string]any{"database_names": []string{dbPath}},
		"backup": map[string]any{
			"path":                     "",
			"retention_policy":         "days",
			"retention_days":           30,
			"gfs_keep_daily":           0,
			"gfs_keep_weekly":          0,
			"gfs_keep_monthly":         0,
			"database_selection_mode":  "all",
			"database_names":           []string{dbPath},
			"database_include_pattern": "",
			"excluded_tables":          []string{},
			"compression_type":         "gzip",
			"compression_level":        6,
			"volume_ids":               []string{volumeID},
		},
	}
	if agentID != "" {
		payload["agent_id"] = agentID
	}
	return payload
}

func TestSetupLoginSessionAndStatic(t *testing.T) {
	e := newTestEnv(t)
	anon := newJarClient()

	st, raw, _ := e.do(anon, http.MethodGet, "/api/v1/auth/state", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	state := decodeObj(t, raw)
	if state["setup_required"] != true {
		t.Fatalf("expected setup_required true, got %v", state["setup_required"])
	}
	if state["user"] != nil {
		t.Fatalf("expected no user before setup, got %v", state["user"])
	}

	st, raw, _ = e.do(anon, http.MethodGet, "/api/v1/volumes", nil, nil)
	requireStatus(t, st, http.StatusUnauthorized, raw)

	// Viewer routes are also protected.
	st, raw, _ = e.do(anon, http.MethodGet, "/api/v1/servers", nil, nil)
	requireStatus(t, st, http.StatusUnauthorized, raw)

	admin, setupState := e.setupAdmin()
	if setupState["setup_required"] != false {
		t.Fatalf("setup_required should be false after setup")
	}
	user := fieldObj(t, setupState, "user")
	if user["is_super_admin"] != true || user["email"] != "admin@example.com" {
		t.Fatalf("unexpected setup user: %v", user)
	}
	if fieldStr(setupState, "current_organization_name") != "Acme" {
		t.Fatalf("unexpected organization name: %v", setupState["current_organization_name"])
	}
	abilities := fieldArr(t, setupState, "abilities")
	if len(abilities) != len(model.Abilities) {
		t.Fatalf("super admin should hold all %d abilities, got %d", len(model.Abilities), len(abilities))
	}

	// Setup can only happen once.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/setup", map[string]any{
		"name": "Second", "email": "second@example.com", "password": "password123",
	}, nil)
	requireStatus(t, st, http.StatusForbidden, raw)

	// Logout clears the session.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/auth/logout", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/auth/state", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	state = decodeObj(t, raw)
	if state["user"] != nil || state["setup_required"] != false {
		t.Fatalf("unexpected logged-out state: %v", state)
	}

	// Wrong password fails validation.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email": "admin@example.com", "password": "wrong-password",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	admin, _ = e.login("admin@example.com", "password123")

	// Cookie-authenticated writes require the X-Requested-With header.
	volBody := map[string]any{
		"name":   "Local",
		"type":   "local",
		"config": map[string]any{"path": filepath.Join(e.dir, "vol")},
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", volBody, nil)
	requireStatus(t, st, 419, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", volBody, xhr())
	requireStatus(t, st, http.StatusCreated, raw)

	// Embedded SPA is served at the root and falls back to index.html for
	// client-side routes, while missing assets and API paths stay 404s.
	st, raw, hdr := e.do(anon, http.MethodGet, "/", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if !strings.Contains(string(raw), `<div id="app"></div>`) {
		t.Fatalf("root did not serve the SPA shell: %s", raw)
	}
	if hdr.Get("Cache-Control") != "no-cache" {
		t.Fatalf("expected no-cache for index.html, got %q", hdr.Get("Cache-Control"))
	}
	st, raw, _ = e.do(anon, http.MethodGet, "/servers/abc/edit", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if !strings.Contains(string(raw), `<div id="app"></div>`) {
		t.Fatalf("SPA fallback did not serve index.html: %s", raw)
	}
	st, _, _ = e.do(anon, http.MethodGet, "/assets/does-not-exist.js", nil, nil)
	requireStatus(t, st, http.StatusNotFound, nil)
	st, raw, _ = e.do(anon, http.MethodGet, "/api/v1/does-not-exist", nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)
	decodeObj(t, raw)
	st, _, _ = e.do(anon, http.MethodPost, "/", nil, nil)
	requireStatus(t, st, http.StatusMethodNotAllowed, nil)
}

func TestProfilePasswordSessionAndTokens(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()

	// Profile update returns fresh auth state.
	st, raw, _ := e.do(admin, http.MethodPut, "/api/v1/auth/profile", map[string]any{
		"name": "Renamed Admin", "email": "admin@example.com",
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	state := decodeObj(t, raw)
	if fieldStr(fieldObj(t, state, "user"), "name") != "Renamed Admin" {
		t.Fatalf("profile update did not persist: %v", state)
	}
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/auth/profile", map[string]any{
		"name": "Renamed Admin", "email": "not-an-email",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Switching to an organization the user does not belong to fails.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/auth/organization", map[string]any{
		"organization_id": "01ZZZZZZZZZZZZZZZZZZZZZZZZ",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Password change requires the current password and confirmation.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/auth/password", map[string]any{
		"current_password":      "wrong",
		"password":              "newpassword123",
		"password_confirmation": "newpassword123",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/auth/password", map[string]any{
		"current_password":      "password123",
		"password":              "newpassword123",
		"password_confirmation": "different123",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/auth/password", map[string]any{
		"current_password":      "password123",
		"password":              "newpassword123",
		"password_confirmation": "newpassword123",
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["ok"] != true {
		t.Fatalf("expected ok true from password change")
	}

	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email": "admin@example.com", "password": "password123",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	admin, _ = e.login("admin@example.com", "newpassword123")

	// Personal API tokens are shown once, authenticate via bearer, and can be
	// revoked.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/tokens", map[string]any{"name": "ci"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := decodeObj(t, raw)
	token := fieldStr(created, "token")
	tokenID := fieldStr(created, "id")
	if !strings.HasPrefix(token, "dsm_") || tokenID == "" {
		t.Fatalf("unexpected token payload: %v", created)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/tokens", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if strings.Contains(string(raw), token) {
		t.Fatalf("token list leaked the raw token: %s", raw)
	}
	tokens := fieldArr(t, decodeObj(t, raw), "tokens")
	if len(tokens) != 1 {
		t.Fatalf("expected 1 token, got %d", len(tokens))
	}

	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/dashboard", nil, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/tokens", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	tokView := fieldArr(t, decodeObj(t, raw), "tokens")[0].(map[string]any)
	if tokView["last_used_at"] == nil {
		t.Fatalf("expected last_used_at to be set after bearer use: %v", tokView)
	}

	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/tokens/"+tokenID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/dashboard", nil, bearer(token))
	requireStatus(t, st, http.StatusUnauthorized, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/tokens/"+tokenID, nil, xhr())
	requireStatus(t, st, http.StatusNotFound, raw)

	// A password update through the users admin endpoint also works.
	user := e.createUser(admin, map[string]any{
		"name": "Target", "email": "target@example.com",
		"password": "password123", "password_confirmation": "password123",
		"role": "viewer",
	})
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(fieldInt(user, "id")), map[string]any{
		"name": "Target", "email": "target@example.com", "role": "viewer",
		"password": "resetpass123", "password_confirmation": "resetpass123",
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	_, targetState := e.login("target@example.com", "resetpass123")
	if targetState["user"] == nil {
		t.Fatalf("target should be able to log in with the reset password")
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestSQLiteBackupRestoreAndResources(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()

	// Volume validation and update.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "S3", "type": "s3", "config": map[string]any{"bucket": "x"},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "NoPath", "type": "local", "config": map[string]any{},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	volPath := filepath.Join(e.dir, "volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volume := e.createVolume(admin, "Local", volPath)
	volID := fieldStr(volume, "id")

	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, map[string]any{
		"name": "Local Renamed", "type": "local", "config": map[string]any{"path": volPath},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "name") != "Local Renamed" {
		t.Fatalf("volume rename did not persist")
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("volume test should succeed: %s", raw)
	}

	// Create a SQLite database and register a server with its backup config.
	dbPath := filepath.Join(e.dir, "sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload("Local SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backup := fieldObj(t, srv, "backup")
	backupID := fieldStr(backup, "id")

	// Secrets are encrypted at rest and never returned by the API.
	mysqlPayload := map[string]any{
		"name": "MySQL", "database_type": "mysql", "host": "localhost", "port": 3306,
		"username": "root", "password": "topsecret",
		"backup": map[string]any{
			"database_selection_mode": "all", "compression_type": "gzip", "compression_level": 6,
			"volume_ids": []string{volID},
		},
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", mysqlPayload, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), "topsecret") {
		t.Fatalf("server response leaked password: %s", raw)
	}
	mysqlSrv := fieldObj(t, decodeObj(t, raw), "server")
	mysqlID := fieldStr(mysqlSrv, "id")
	if mysqlSrv["has_password"] != true {
		t.Fatalf("expected has_password true: %v", mysqlSrv)
	}
	// Updating without a password keeps the stored one.
	mysqlPayload["name"] = "MySQL Renamed"
	mysqlPayload["password"] = ""
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/servers/"+mysqlID, mysqlPayload, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	updatedMySQL := fieldObj(t, decodeObj(t, raw), "server")
	if updatedMySQL["has_password"] != true {
		t.Fatalf("blank password update should preserve the stored password: %v", updatedMySQL)
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/servers", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if strings.Contains(string(raw), "topsecret") {
		t.Fatalf("server list leaked password: %s", raw)
	}

	// Validation: missing host for a networked type, bad backup config.
	badPayload := sqliteServerPayload("", dbPath, volID, "")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", badPayload, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", map[string]any{
		"name": "No backup", "database_type": "mysql", "host": "localhost",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Connection test and discovery.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	testRes := decodeObj(t, raw)
	if testRes["success"] != true {
		t.Fatalf("connection test failed: %s", raw)
	}

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/discover", map[string]any{
		"name": "Adhoc", "database_type": "sqlite", "extra_config": map[string]any{"database_names": []string{dbPath}},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	discovered := fieldArr(t, decodeObj(t, raw), "databases")
	if len(discovered) != 1 || discovered[0] != dbPath {
		t.Fatalf("unexpected discovered databases: %v", discovered)
	}

	// Schedules: invalid cron rejected, valid schedule attaches backups.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/schedules", map[string]any{
		"name": "Bad", "expression": "not a cron", "backup_ids": []string{backupID},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/schedules", map[string]any{
		"name": "Nightly", "expression": "0 2 * * *", "backup_ids": []string{backupID},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	scheduleID := fieldStr(fieldObj(t, decodeObj(t, raw), "schedule"), "id")
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/schedules", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	schedList := decodeObj(t, raw)
	if len(fieldArr(t, schedList, "schedules")) != 1 {
		t.Fatalf("expected 1 schedule: %s", raw)
	}
	schedBackups := fieldArr(t, schedList, "backups")
	attached := false
	for _, item := range schedBackups {
		b := item.(map[string]any)
		if b["id"] == backupID && b["backup_schedule_id"] == scheduleID {
			attached = true
		}
	}
	if !attached {
		t.Fatalf("expected backup attached to schedule: %s", raw)
	}

	// Run a backup and wait for the local worker.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobsCreated := fieldArr(t, decodeObj(t, raw), "jobs")
	if len(jobsCreated) != 1 {
		t.Fatalf("expected 1 backup job, got %d", len(jobsCreated))
	}
	jobID := fieldStr(jobsCreated[0].(map[string]any), "id")
	doneJob := e.waitJob(admin, jobID, model.JobCompleted)
	if doneJob["kind"] != model.JobKindBackup {
		t.Fatalf("unexpected job kind: %v", doneJob["kind"])
	}
	if len(fieldArr(t, doneJob, "log_entries")) == 0 {
		t.Fatalf("expected log entries on completed job")
	}

	// The worker picked up the scheduled attachment? No: manual trigger only.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/jobs?status=completed&kind=backup", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(fieldArr(t, decodeObj(t, raw), "jobs")) < 1 {
		t.Fatalf("expected jobs list to include the completed backup")
	}

	// Snapshot list, detail, comment, lock and download.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d: %s", len(snaps), raw)
	}
	snap := snaps[0].(map[string]any)
	snapID := fieldStr(snap, "id")
	if fieldStr(snap, "filename") == "" || fieldInt(snap, "file_size") <= 0 {
		t.Fatalf("snapshot missing file metadata: %v", snap)
	}
	if fieldStr(snap, "database_type") != "sqlite" || fieldStr(snap, "server_name") != "Local SQLite" {
		t.Fatalf("snapshot metadata mismatch: %v", snap)
	}
	if len(fieldArr(t, snap, "files")) != 1 {
		t.Fatalf("expected one snapshot file: %v", snap)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "snapshot"), "id") != snapID {
		t.Fatalf("snapshot detail id mismatch")
	}

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/comment", map[string]any{"comment": "before deploy"}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "snapshot"), "comment") != "before deploy" {
		t.Fatalf("snapshot comment not saved: %s", raw)
	}

	st, raw, hdr := e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(raw) == 0 || raw[0] != 0x1f || (len(raw) > 1 && raw[1] != 0x8b) {
		t.Fatalf("download is not a gzip archive (len=%d)", len(raw))
	}
	if !strings.Contains(hdr.Get("Content-Disposition"), fieldStr(snap, "filename")) {
		t.Fatalf("unexpected Content-Disposition: %q", hdr.Get("Content-Disposition"))
	}

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/lock", map[string]any{"locked": true}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldObj(t, decodeObj(t, raw), "snapshot")["locked"] != true {
		t.Fatalf("snapshot should be locked")
	}
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/lock", map[string]any{"locked": false}, xhr())
	requireStatus(t, st, http.StatusOK, raw)

	// Restore overwrites the database with the saved contents.
	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJob := fieldObj(t, decodeObj(t, raw), "job")
	if fieldStr(restoreJob, "kind") != model.JobKindRestore {
		t.Fatalf("unexpected restore job: %v", restoreJob)
	}
	e.waitJob(admin, fieldStr(restoreJob, "id"), model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore did not bring back data: notes count=%d", got)
	}

	// Restore rejects a target with a different database type.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     mysqlID,
		"target_database_name": "sample",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id": "01ZZZZZZZZZZZZZZZZZZZZZZZZ",
	}, xhr())
	requireStatus(t, st, http.StatusNotFound, raw)

	// Delete the unlocked snapshot and its file.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	e.waitSnapshotDeleted(admin, snapID)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)

	// Deleting the schedule detaches the backup.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/schedules/"+scheduleID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/schedules", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	for _, item := range fieldArr(t, decodeObj(t, raw), "backups") {
		b := item.(map[string]any)
		if b["id"] == backupID && b["backup_schedule_id"] != nil {
			t.Fatalf("backup should be detached after schedule deletion: %v", b)
		}
	}

	// Volumes in use cannot be deleted; deleting servers frees the volume.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/volumes/"+volID, nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/servers/"+srvID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/servers/"+mysqlID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/volumes/"+volID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/volumes", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(fieldArr(t, decodeObj(t, raw), "volumes")) != 0 {
		t.Fatalf("expected no volumes after cleanup: %s", raw)
	}

	// Sanity: dashboard still responds with empty collections after cleanup.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/dashboard", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	dash := decodeObj(t, raw)
	_ = fieldObj(t, dash, "stats")
	_ = fieldArr(t, dash, "chart")
	if fieldStr(state, "current_organization_id") == "" {
		t.Fatalf("missing organization id in setup state")
	}
}

func TestPermissionsByAbility(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")

	viewer := e.createUser(admin, map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	if fieldInt(viewer, "id") == 0 || len(fieldArr(t, viewer, "abilities")) != 0 {
		t.Fatalf("unexpected viewer payload: %v", viewer)
	}
	e.createUser(admin, map[string]any{
		"name": "Operator", "email": "operator@example.com", "role": "operator",
		"password": "password123", "password_confirmation": "password123",
	})

	viewerClient, _ := e.login("viewer@example.com", "password123")
	operatorClient, _ := e.login("operator@example.com", "password123")

	// Read endpoints need no ability.
	for _, path := range []string{
		"/api/v1/dashboard", "/api/v1/servers", "/api/v1/snapshots", "/api/v1/jobs",
		"/api/v1/volumes", "/api/v1/schedules", "/api/v1/agents", "/api/v1/users", "/api/v1/tokens",
	} {
		st, raw, _ := e.do(viewerClient, http.MethodGet, path, nil, nil)
		requireStatus(t, st, http.StatusOK, raw)
	}

	// Every Configuration/Operations write is denied to a viewer.
	for _, path := range []string{
		"/api/v1/servers", "/api/v1/volumes", "/api/v1/schedules", "/api/v1/agents",
		"/api/v1/users", "/api/v1/servers/test", "/api/v1/servers/discover",
	} {
		st, raw, _ := e.do(viewerClient, http.MethodPost, path, map[string]any{}, xhr())
		requireStatus(t, st, http.StatusForbidden, raw)
	}
	// Action abilities are also checked before resource lookup.
	st, raw, _ := e.do(viewerClient, http.MethodDelete, "/api/v1/snapshots/nope", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewerClient, http.MethodGet, "/api/v1/snapshots/nope/download", "", nil)
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewerClient, http.MethodPost, "/api/v1/snapshots/nope/restore", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	// Admin reaches the handler and gets 404 for the unknown id.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/nope", nil, xhr())
	requireStatus(t, st, http.StatusNotFound, raw)

	// An operator may run backups but not configure servers/volumes/etc.
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/servers", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/volumes", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/schedules", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/agents", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/users", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Personal API tokens inherit the caller's abilities.
	st, raw, _ = e.do(viewerClient, http.MethodPost, "/api/v1/tokens", map[string]any{"name": "viewer token"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	viewerToken := fieldStr(decodeObj(t, raw), "token")
	st, raw, _ = e.do(newJarClient(), http.MethodGet, "/api/v1/servers", nil, bearer(viewerToken))
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "nope", "type": "local", "config": map[string]any{"path": e.dir},
	}, bearer(viewerToken))
	requireStatus(t, st, http.StatusForbidden, raw)

	// Job cancellation is gated by the ability matching the job kind.
	volPath := filepath.Join(e.dir, "vol")
	_ = os.MkdirAll(volPath, 0o755)
	volume := e.createVolume(admin, "Local", volPath)
	dbPath := filepath.Join(e.dir, "sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload("SQLite", dbPath, fieldStr(volume, "id"), ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")

	// Agent jobs are not picked up by the local worker, keeping them pending.
	agent, err := e.st.CreateAgent(orgID, "placeholder", cryptox.HashToken("placeholder-token"))
	if err != nil {
		t.Fatalf("create placeholder agent: %v", err)
	}
	agentID := agent.ID
	makeJob := func(kind string) string {
		j := &model.Job{
			OrganizationID:   orgID,
			DatabaseServerID: &srvID,
			BackupID:         &backupID,
			Kind:             kind,
			TriggerSource:    "manual",
			DatabaseName:     "(all)",
			AgentID:          &agentID,
		}
		if err := e.st.CreateJob(j); err != nil {
			t.Fatalf("create job: %v", err)
		}
		return j.ID
	}
	jobForOperator := makeJob(model.JobKindBackup)
	jobForViewer := makeJob(model.JobKindBackup)
	restoreJobForViewer := makeJob(model.JobKindRestore)

	st, raw, _ = e.do(viewerClient, http.MethodPost, "/api/v1/jobs/"+jobForViewer+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewerClient, http.MethodPost, "/api/v1/jobs/"+restoreJobForViewer+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/jobs/"+jobForOperator+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "status") != model.JobCancelled {
		t.Fatalf("job was not cancelled by operator: %s", raw)
	}
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/jobs/"+restoreJobForViewer+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	// Cancelling an already-cancelled job is a validation error.
	st, raw, _ = e.do(operatorClient, http.MethodPost, "/api/v1/jobs/"+jobForOperator+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	// Unknown job.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/jobs/nope", nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)
}

func TestUserGuardsAndSuperAdminRules(t *testing.T) {
	e := newTestEnv(t)
	admin, adminState := e.setupAdmin()
	adminID := fieldInt(fieldObj(t, adminState, "user"), "id")

	super2 := e.createUser(admin, map[string]any{
		"name": "Super Two", "email": "super2@example.com",
		"password": "password123", "password_confirmation": "password123",
		"role": "admin", "is_super_admin": true,
	})
	if super2["is_super_admin"] != true {
		t.Fatalf("super admin should be able to create another super admin: %v", super2)
	}
	super2ID := fieldInt(super2, "id")

	orgAdmin := e.createUser(admin, map[string]any{
		"name": "Org Admin", "email": "orgadmin@example.com",
		"password": "password123", "password_confirmation": "password123",
		"role": "admin", "is_super_admin": false,
	})
	if orgAdmin["is_super_admin"] != false {
		t.Fatalf("orgAdmin should not be super admin")
	}
	orgAdminID := fieldInt(orgAdmin, "id")
	orgAdminClient, _ := e.login("orgadmin@example.com", "password123")

	// A non-super-admin cannot grant super admin.
	created := e.createUser(orgAdminClient, map[string]any{
		"name": "Sneaky", "email": "sneaky@example.com",
		"password": "password123", "password_confirmation": "password123",
		"role": "viewer", "is_super_admin": true,
	})
	if created["is_super_admin"] != false {
		t.Fatalf("non-super admin must not be able to grant super admin: %v", created)
	}

	// A non-super-admin cannot modify or delete a super admin.
	st, raw, _ := e.do(orgAdminClient, http.MethodPut, "/api/v1/users/"+itoa(super2ID), map[string]any{
		"name": "Hacked", "email": "super2@example.com", "role": "admin", "is_super_admin": false,
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(orgAdminClient, http.MethodDelete, "/api/v1/users/"+itoa(super2ID), nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// A non-super-admin cannot promote themselves.
	st, raw, _ = e.do(orgAdminClient, http.MethodPut, "/api/v1/users/"+itoa(orgAdminID), map[string]any{
		"name": "Org Admin", "email": "orgadmin@example.com", "role": "admin", "is_super_admin": true,
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldObj(t, decodeObj(t, raw), "user")["is_super_admin"] != false {
		t.Fatalf("non-super admin self-update must not grant super admin")
	}

	// Nobody can delete their own account.
	st, raw, _ = e.do(orgAdminClient, http.MethodDelete, "/api/v1/users/"+itoa(orgAdminID), nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/users/"+itoa(adminID), nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// The last super admin cannot be demoted.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/users/"+itoa(super2ID), nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(adminID), map[string]any{
		"name": "Admin", "email": "admin@example.com", "role": "admin", "is_super_admin": false,
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	if !strings.Contains(string(raw), "At least one super admin must remain.") {
		t.Fatalf("unexpected last-super-admin error: %s", raw)
	}

	// Validation on create/update.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "", "email": "x@example.com", "password": "password123", "password_confirmation": "password123",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "Short", "email": "short@example.com", "password": "short", "password_confirmation": "short",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "Mismatch", "email": "mismatch@example.com", "password": "password123", "password_confirmation": "password456",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "BadRole", "email": "badrole@example.com", "password": "password123", "password_confirmation": "password123", "role": "owner",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/users", map[string]any{
		"name": "Dup", "email": "admin@example.com", "password": "password123", "password_confirmation": "password123",
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Full update (including password) and deletion of a regular user.
	regular := e.createUser(admin, map[string]any{
		"name": "Regular", "email": "regular@example.com",
		"password": "password123", "password_confirmation": "password123", "role": "viewer",
	})
	regularID := fieldInt(regular, "id")
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/users/"+itoa(regularID), map[string]any{
		"name": "Regular Operator", "email": "regular2@example.com", "role": "operator",
		"password": "newpass123", "password_confirmation": "newpass123",
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	updated := fieldObj(t, decodeObj(t, raw), "user")
	if fieldStr(updated, "name") != "Regular Operator" || fieldStr(updated, "email") != "regular2@example.com" || fieldStr(updated, "role") != "operator" {
		t.Fatalf("user update did not apply: %v", updated)
	}
	if len(fieldArr(t, updated, "abilities")) == 0 {
		t.Fatalf("operator should have abilities: %v", updated)
	}
	_, opState := e.login("regular2@example.com", "newpass123")
	if fieldStr(fieldObj(t, opState, "user"), "role") != "operator" {
		t.Fatalf("expected operator role after update: %v", opState)
	}

	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/users/"+itoa(regularID), nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/auth/login", map[string]any{
		"email": "regular2@example.com", "password": "newpass123",
	}, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/users", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	usersList := decodeObj(t, raw)
	if len(fieldArr(t, usersList, "roles")) != len(model.RoleOrder) {
		t.Fatalf("expected %d roles, got %v", len(model.RoleOrder), usersList["roles"])
	}
	if len(fieldArr(t, usersList, "abilities")) != len(model.Abilities) {
		t.Fatalf("expected ability catalogue in users response")
	}
}

func TestAgentsProtocolAndAgentJobs(t *testing.T) {
	e := newTestEnv(t)
	admin, setupState := e.setupAdmin()
	_ = setupState

	volPath := filepath.Join(e.dir, "volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volID := fieldStr(e.createVolume(admin, "Local", volPath), "id")
	dbPath := filepath.Join(e.dir, "sample.db")
	createSQLiteDB(t, dbPath)

	// Register two agents.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/agents", map[string]any{"name": "Agent One"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := decodeObj(t, raw)
	agent1 := fieldObj(t, created, "agent")
	agent1ID := fieldStr(agent1, "id")
	token1 := fieldStr(created, "token")
	if fieldStr(agent1, "status") != "never" || agent1["online"] != false {
		t.Fatalf("new agent should be never/offline: %v", agent1)
	}

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/agents", map[string]any{"name": "Agent Two"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	agent2 := fieldObj(t, decodeObj(t, raw), "agent")
	agent2ID := fieldStr(agent2, "id")
	token2 := fieldStr(decodeObj(t, raw), "token")

	// Agent auth: unknown token is 401.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{}, bearer("bogus"))
	requireStatus(t, st, http.StatusUnauthorized, raw)

	// Heartbeat falls back to headers for version metadata.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{},
		bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)
	_ = agent2ID

	// Version/commit can be sent as headers.
	hdr := map[string]string{
		"Authorization":          "Bearer " + token1,
		"X-Databasement-Version": "2.3.4",
		"X-Databasement-Commit":  "abc12345",
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{}, hdr)
	requireStatus(t, st, http.StatusOK, raw)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/agents", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	agents := fieldArr(t, decodeObj(t, raw), "agents")
	if len(agents) != 2 {
		t.Fatalf("expected 2 agents, got %d", len(agents))
	}
	var live map[string]any
	for _, item := range agents {
		a := item.(map[string]any)
		if a["id"] == agent1ID {
			live = a
		}
	}
	if live == nil || live["status"] != "online" || live["online"] != true || live["version"] != "2.3.4" || live["commit_hash"] != "abc12345" {
		t.Fatalf("agent heartbeat not reflected: %v", live)
	}

	// Register an agent-backed server and queue a backup job for it.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers",
		sqliteServerPayload("Remote SQLite", dbPath, volID, agent1ID), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")
	if srv["agent_id"] != agent1ID {
		t.Fatalf("server not bound to agent: %v", srv)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/agents", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	for _, item := range fieldArr(t, decodeObj(t, raw), "agents") {
		a := item.(map[string]any)
		if a["id"] == agent1ID && fieldInt(a, "server_count") != 1 {
			t.Fatalf("expected server_count 1 for agent, got %v", a["server_count"])
		}
	}

	// Hook scripts are sent inside the work order so the agent runs them.
	agentScript := `echo "agent hook ran"`
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/settings/backup", backupSettingsWithScripts(agentScript, ""), xhr())
	requireStatus(t, st, http.StatusOK, raw)

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")

	// Agent claims the job and receives a self-contained work order.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)
	claim := decodeObj(t, raw)
	claimed := fieldObj(t, claim, "job")
	if fieldStr(claimed, "id") != jobID || fieldStr(claimed, "kind") != model.JobKindBackup {
		t.Fatalf("unexpected claim: %v", claimed)
	}
	if fieldInt(claimed, "lease_seconds") != jobs.AgentLeaseSeconds {
		t.Fatalf("unexpected lease: %v", claimed["lease_seconds"])
	}
	wo := fieldObj(t, claimed, "work_order")
	if fieldStr(wo, "kind") != model.JobKindBackup || fieldStr(fieldObj(t, wo, "server"), "id") != srvID {
		t.Fatalf("unexpected work order: %v", wo)
	}
	if fieldStr(wo, "post_backup_script") != agentScript {
		t.Fatalf("work order missing post-backup script: %v", wo)
	}
	if len(fieldArr(t, wo, "volumes")) != 1 {
		t.Fatalf("work order should include the volume: %v", wo)
	}

	// No more pending jobs.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["job"] != nil {
		t.Fatalf("expected no second job: %s", raw)
	}

	// Another agent cannot heartbeat or ack someone else's job.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/heartbeat", map[string]any{}, bearer(token2))
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/ack", map[string]any{}, bearer(token2))
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/unknown/heartbeat", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusNotFound, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/heartbeat", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)

	// Ack requires backup_result for backup jobs.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/ack", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	ackPayload := map[string]any{
		"logs": []map[string]any{
			{"ts": time.Now().UTC().Format(model.TimeFormat), "level": "info", "message": "agent finished dump"},
		},
		"duration_ms": 1234,
		"backup_result": map[string]any{
			"filename":         "Local-SQLite-2026-01-01.gz",
			"file_size":        42,
			"checksum":         "abc123",
			"database_name":    dbPath,
			"database_type":    "sqlite",
			"compression_type": "gzip",
			"files": []map[string]any{
				{"volume_id": volID, "volume_name": "Local", "status": "completed"},
			},
		},
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/ack", ackPayload, bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/jobs/"+jobID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	done := fieldObj(t, decodeObj(t, raw), "job")
	if fieldStr(done, "status") != model.JobCompleted || fieldInt(done, "duration_ms") != 1234 {
		t.Fatalf("job not completed from ack: %v", done)
	}
	logs := fieldArr(t, done, "log_entries")
	foundAckLog := false
	for _, item := range logs {
		if fieldStr(item.(map[string]any), "message") == "agent finished dump" {
			foundAckLog = true
		}
	}
	if !foundAckLog {
		t.Fatalf("ack logs were not stored: %v", logs)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snaps) != 1 {
		t.Fatalf("expected snapshot created from agent ack: %s", raw)
	}
	snap := snaps[0].(map[string]any)
	if fieldStr(snap, "filename") != "Local-SQLite-2026-01-01.gz" || fieldStr(snap, "checksum") != "abc123" ||
		fieldStr(snap, "database_type") != "sqlite" || fieldInt(snap, "file_size") != 42 {
		t.Fatalf("unexpected snapshot from ack: %v", snap)
	}
	if len(fieldArr(t, snap, "files")) != 1 {
		t.Fatalf("expected one snapshot file from ack: %v", snap)
	}
	// Heartbeat after completion is a conflict.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/heartbeat", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusConflict, raw)

	// Fail flow.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	failJobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id") != failJobID {
		t.Fatalf("expected to claim the fail-flow job")
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+failJobID+"/fail", map[string]any{
		"error_message": "disk full",
		"duration_ms":   50,
		"logs": []map[string]any{
			{"ts": time.Now().UTC().Format(model.TimeFormat), "level": "info", "message": "starting"},
		},
	}, bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/jobs/"+failJobID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	failed := fieldObj(t, decodeObj(t, raw), "job")
	if fieldStr(failed, "status") != model.JobFailed || !strings.Contains(fieldStr(failed, "error_message"), "disk full") {
		t.Fatalf("fail flow not reflected: %v", failed)
	}
	if fieldInt(failed, "duration_ms") != 50 {
		t.Fatalf("fail flow duration not recorded: %v", failed["duration_ms"])
	}

	// Cancel flow while running on an agent.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	cancelJobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/jobs/"+cancelJobID+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+cancelJobID+"/heartbeat", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusConflict, raw)

	// Rename and regenerate token.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/agents/"+agent1ID, map[string]any{"name": "Agent One Renamed"}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "agent"), "name") != "Agent One Renamed" {
		t.Fatalf("agent rename failed: %s", raw)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/agents/"+agent1ID+"/regenerate-token", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	newToken := fieldStr(decodeObj(t, raw), "token")
	if newToken == "" || newToken == token1 {
		t.Fatalf("regenerate token did not return a fresh token")
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{}, bearer(token1))
	requireStatus(t, st, http.StatusUnauthorized, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{}, bearer(newToken))
	requireStatus(t, st, http.StatusOK, raw)

	// Deleting agents: agents with servers can be deleted (server becomes local).
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/agents/"+agent1ID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/agents/"+agent2ID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/agents/"+agent2ID, nil, xhr())
	requireStatus(t, st, http.StatusNotFound, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/agents", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(fieldArr(t, decodeObj(t, raw), "agents")) != 0 {
		t.Fatalf("expected no agents after deletion: %s", raw)
	}
}
