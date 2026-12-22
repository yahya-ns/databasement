package api_test

import (
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"databasement/internal/engine"
	"databasement/internal/model"
)

type apiFakeGDriveFile struct {
	id      string
	name    string
	parent  string
	content []byte
}

type apiFakeGDrive struct {
	clientID     string
	clientSecret string
	refreshToken string
	accessToken  string

	mu     sync.Mutex
	files  map[string]*apiFakeGDriveFile
	nextID int
}

func newAPIFakeGDrive(t *testing.T, clientID, clientSecret, refreshToken string) (*httptest.Server, *apiFakeGDrive) {
	t.Helper()
	fake := &apiFakeGDrive{
		clientID:     clientID,
		clientSecret: clientSecret,
		refreshToken: refreshToken,
		accessToken:  "api-fake-access-token",
		files:        map[string]*apiFakeGDriveFile{},
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(srv.Close)
	oldToken, oldAPI, oldUpload := engine.GDriveTokenURL, engine.GDriveAPIBaseURL, engine.GDriveUploadBaseURL
	engine.GDriveTokenURL = srv.URL + "/token"
	engine.GDriveAPIBaseURL = srv.URL + "/drive/v3"
	engine.GDriveUploadBaseURL = srv.URL + "/upload/drive/v3"
	t.Cleanup(func() {
		engine.GDriveTokenURL, engine.GDriveAPIBaseURL, engine.GDriveUploadBaseURL = oldToken, oldAPI, oldUpload
	})
	return srv, fake
}

func apiGDriveError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"error":{"code":%d,"message":%q}}`, status, message)
}

func (f *apiFakeGDrive) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && r.URL.Path == "/token" {
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("client_id") != f.clientID ||
			r.Form.Get("client_secret") != f.clientSecret || r.Form.Get("refresh_token") != f.refreshToken {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"invalid refresh token"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600}`, f.accessToken)
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+f.accessToken {
		apiGDriveError(w, http.StatusUnauthorized, "invalid token")
		return
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/drive/v3/files") && r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files":
		f.list(w, r)
	case strings.HasPrefix(r.URL.Path, "/drive/v3/files/") && r.Method == http.MethodGet:
		f.download(w, strings.TrimPrefix(r.URL.Path, "/drive/v3/files/"))
	case strings.HasPrefix(r.URL.Path, "/drive/v3/files/") && r.Method == http.MethodDelete:
		f.delete(w, strings.TrimPrefix(r.URL.Path, "/drive/v3/files/"))
	case strings.HasPrefix(r.URL.Path, "/upload/drive/v3/files"):
		f.upload(w, r)
	default:
		apiGDriveError(w, http.StatusNotFound, "unknown endpoint")
	}
}

var apiGDriveNameQuery = regexp.MustCompile(`name = '((?:\\.|[^'])*)'`)

func unescapeAPIDriveQuery(value string) string {
	value = strings.ReplaceAll(value, `\'`, `'`)
	return strings.ReplaceAll(value, `\\`, `\`)
}

func (f *apiFakeGDrive) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	match := apiGDriveNameQuery.FindStringSubmatch(q)
	if len(match) != 2 {
		apiGDriveError(w, http.StatusBadRequest, "missing name")
		return
	}
	name := unescapeAPIDriveQuery(match[1])
	f.mu.Lock()
	defer f.mu.Unlock()
	files := []map[string]string{}
	for _, file := range f.files {
		if file.name == name {
			files = append(files, map[string]string{"id": file.id, "name": file.name})
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
}

func (f *apiFakeGDrive) download(w http.ResponseWriter, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[id]
	if !ok {
		apiGDriveError(w, http.StatusNotFound, "File not found")
		return
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(file.content)
}

func (f *apiFakeGDrive) delete(w http.ResponseWriter, id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.files[id]; !ok {
		apiGDriveError(w, http.StatusNotFound, "File not found")
		return
	}
	delete(f.files, id)
	w.WriteHeader(http.StatusNoContent)
}

func (f *apiFakeGDrive) upload(w http.ResponseWriter, r *http.Request) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/related" {
		apiGDriveError(w, http.StatusBadRequest, "invalid content type")
		return
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	metaPart, err := reader.NextPart()
	if err != nil {
		apiGDriveError(w, http.StatusBadRequest, "invalid multipart")
		return
	}
	metaData, _ := io.ReadAll(metaPart)
	contentPart, err := reader.NextPart()
	if err != nil {
		apiGDriveError(w, http.StatusBadRequest, "invalid multipart")
		return
	}
	content, _ := io.ReadAll(contentPart)
	var meta struct {
		Name    string   `json:"name"`
		Parents []string `json:"parents"`
	}
	_ = json.Unmarshal(metaData, &meta)
	parent := ""
	if len(meta.Parents) > 0 {
		parent = meta.Parents[0]
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/upload/drive/v3/files"), "/"); r.Method == http.MethodPatch && id != "" {
		file, ok := f.files[id]
		if !ok {
			apiGDriveError(w, http.StatusNotFound, "File not found")
			return
		}
		file.name = meta.Name
		file.content = content
		_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
		return
	}
	f.nextID++
	id := fmt.Sprintf("api-file-%d", f.nextID)
	f.files[id] = &apiFakeGDriveFile{id: id, name: meta.Name, parent: parent, content: content}
	_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
}

func (f *apiFakeGDrive) storedFiles() map[string]apiFakeGDriveFile {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]apiFakeGDriveFile{}
	for id, file := range f.files {
		out[id] = *file
	}
	return out
}

func gdriveVolumePayload(name string, cfg map[string]any) map[string]any {
	base := map[string]any{
		"client_id":     "client-id",
		"client_secret": "super-secret-client",
		"refresh_token": "super-secret-refresh",
	}
	for k, v := range cfg {
		base[k] = v
	}
	return map[string]any{"name": name, "type": "gdrive", "config": base}
}

func TestGDriveVolumeEncryptionRedactionAndConnection(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")
	const secret = "super-secret-client"
	const refresh = "super-secret-refresh"
	_, fake := newAPIFakeGDrive(t, "client-id", secret, refresh)
	dbPath := filepath.Join(e.dir, "test.db")

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		gdriveVolumePayload("GDrive Backups", map[string]any{"folder_id": "folder-123"}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	for _, leaked := range []string{secret, refresh} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("volume response leaked secret %q: %s", leaked, raw)
		}
	}
	vol := fieldObj(t, decodeObj(t, raw), "volume")
	volID := fieldStr(vol, "id")
	cfg := fieldObj(t, vol, "config")
	for _, key := range []string{"client_secret", "refresh_token"} {
		if v, ok := cfg[key]; ok && v != "" {
			t.Fatalf("%s should be redacted, got %v", key, v)
		}
	}
	if fieldStr(cfg, "folder_id") != "folder-123" || fieldStr(cfg, "client_id") != "client-id" {
		t.Fatalf("unexpected gdrive config: %v", cfg)
	}

	rawCfg := rawVolumeConfig(t, dbPath, volID)
	for _, key := range []string{"client_secret", "refresh_token"} {
		value, _ := rawCfg[key].(string)
		if value == "" || value == secret || value == refresh || strings.Contains(value, secret) || strings.Contains(value, refresh) {
			t.Fatalf("%s should be encrypted at rest, got %q", key, value)
		}
	}
	stored, err := e.st.GetVolume(orgID, volID)
	if err != nil {
		t.Fatalf("get stored volume: %v", err)
	}
	if stored.Config["client_secret"] != secret || stored.Config["refresh_token"] != refresh {
		t.Fatalf("stored secrets did not decrypt: %v", stored.Config)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/volumes", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	for _, leaked := range []string{secret, refresh} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("volume list leaked secret %q: %s", leaked, raw)
		}
	}

	// Connection test writes, reads and deletes a probe file.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("GDrive test connection should succeed: %s", raw)
	}
	if files := fake.storedFiles(); len(files) != 0 {
		t.Fatalf("probe files left behind: %v", files)
	}

	// Updating with blank secrets keeps the stored encrypted values.
	update := gdriveVolumePayload("GDrive Renamed", map[string]any{
		"client_secret": "", "refresh_token": "", "folder_id": "folder-456",
	})
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, update, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	for _, leaked := range []string{secret, refresh} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("update response leaked secret %q: %s", leaked, raw)
		}
	}
	rawCfg = rawVolumeConfig(t, dbPath, volID)
	for _, key := range []string{"client_secret", "refresh_token"} {
		value, _ := rawCfg[key].(string)
		if value == "" || value == secret || value == refresh {
			t.Fatalf("updated %s should remain encrypted at rest: %q", key, value)
		}
	}
	stored, err = e.st.GetVolume(orgID, volID)
	if err != nil || stored.Config["client_secret"] != secret || stored.Config["refresh_token"] != refresh {
		t.Fatalf("blank update should retain stored secrets, err=%v config=%v", err, stored)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("test connection should still succeed with retained secrets: %s", raw)
	}

	// Wrong credentials fail clearly without leaking any secret.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes",
		gdriveVolumePayload("Wrong Token", map[string]any{"refresh_token": "wrong-refresh-token"}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	badID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+badID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	failed := decodeObj(t, raw)
	if failed["success"] != false || !strings.Contains(fieldStr(failed, "message"), "authentication failed") {
		t.Fatalf("expected authentication failure, got %s", raw)
	}
	for _, leaked := range []string{secret, refresh, "wrong-refresh-token", "client-secret"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("failure message leaked %q: %s", leaked, raw)
		}
	}
}

func TestGDriveVolumeValidation(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	base := func() map[string]any {
		return map[string]any{
			"client_id": "client-id", "client_secret": "secret", "refresh_token": "refresh",
		}
	}
	cases := []struct {
		name   string
		config map[string]any
	}{
		{"missing client_id", func() map[string]any { c := base(); delete(c, "client_id"); return c }()},
		{"blank client_id", func() map[string]any { c := base(); c["client_id"] = "   "; return c }()},
		{"missing client_secret", func() map[string]any { c := base(); delete(c, "client_secret"); return c }()},
		{"missing refresh_token", func() map[string]any { c := base(); delete(c, "refresh_token"); return c }()},
		{"client_id not string", func() map[string]any { c := base(); c["client_id"] = 123; return c }()},
		{"client_id too long", func() map[string]any { c := base(); c["client_id"] = strings.Repeat("a", 256); return c }()},
		{"client_secret too long", func() map[string]any { c := base(); c["client_secret"] = strings.Repeat("a", 1001); return c }()},
		{"refresh_token too long", func() map[string]any { c := base(); c["refresh_token"] = strings.Repeat("a", 2001); return c }()},
		{"folder_id invalid chars", func() map[string]any { c := base(); c["folder_id"] = "bad/folder"; return c }()},
		{"folder_id too long", func() map[string]any { c := base(); c["folder_id"] = strings.Repeat("a", 256); return c }()},
	}
	for _, tc := range cases {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
			"name": tc.name, "type": "gdrive", "config": tc.config,
		}, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// Minimal config is accepted, fields are trimmed and blank folder_id dropped.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Minimal", "type": "gdrive", "config": map[string]any{
			"client_id": " client-id ", "client_secret": " secret ", "refresh_token": " refresh ", "folder_id": "  ",
		},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	cfg := fieldObj(t, fieldObj(t, decodeObj(t, raw), "volume"), "config")
	if fieldStr(cfg, "client_id") != "client-id" {
		t.Fatalf("client_id not trimmed: %v", cfg)
	}
	if _, ok := cfg["folder_id"]; ok {
		t.Fatalf("blank folder_id should be omitted: %v", cfg)
	}
}

func TestGDriveBackupRestoreVerifyAndDelete(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	const secret = "backup-secret-client"
	const refresh = "backup-secret-refresh"
	_, fake := newAPIFakeGDrive(t, "client-id", secret, refresh)

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		gdriveVolumePayload("GDrive Backups", map[string]any{
			"client_secret": secret, "refresh_token": refresh,
		}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")

	dbPath := filepath.Join(e.dir, "gdrive-sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers",
		sqliteServerPayload("GDrive SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srvInfo := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srvInfo, "id")
	backupID := fieldStr(fieldObj(t, srvInfo, "backup"), "id")

	// Backup uploads the archive to Google Drive.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup",
		map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	e.waitJob(admin, jobID, model.JobCompleted)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d: %s", len(snaps), raw)
	}
	snap := snaps[0].(map[string]any)
	snapID := fieldStr(snap, "id")
	files := fake.storedFiles()
	if len(files) != 1 {
		t.Fatalf("expected one Google Drive file, got %v", files)
	}
	var stored []byte
	for _, file := range files {
		stored = file.content
	}
	if len(stored) < 2 || stored[0] != 0x1f || stored[1] != 0x8b {
		t.Fatalf("stored archive is not a gzip file (len=%d)", len(stored))
	}

	// Snapshot download streams the same archive back from Google Drive.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if string(raw) != string(stored) {
		t.Fatalf("downloaded archive differs from Google Drive content")
	}

	// Restore downloads the archive from Google Drive and restores the database.
	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJobID := fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id")
	e.waitJob(admin, restoreJobID, model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore from Google Drive did not restore data: count=%d", got)
	}

	// File verification finds the stored file.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result := fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "files") != 1 || fieldInt(result, "missing_files") != 0 {
		t.Fatalf("unexpected verify result: %v", result)
	}

	// Deleting the snapshot removes the Google Drive file.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if files := fake.storedFiles(); len(files) != 0 {
		t.Fatalf("snapshot delete left Google Drive files: %v", files)
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID, nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)
}
