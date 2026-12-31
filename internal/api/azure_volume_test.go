package api_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"databasement/internal/model"
)

const apiAzureAccountKey = "YXBpLXN1cGVyLXNlY3JldC1hY2NvdW50LWtleQ=="

type apiFakeAzure struct {
	account string
	key     string

	mu    sync.Mutex
	blobs map[string][]byte
}

func newAPIFakeAzure(t *testing.T, account, key string) (*httptest.Server, *apiFakeAzure) {
	t.Helper()
	fake := &apiFakeAzure{account: account, key: key, blobs: map[string][]byte{}}
	srv := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(srv.Close)
	return srv, fake
}

func (f *apiFakeAzure) verify(r *http.Request) bool {
	headerNames := []string{}
	values := map[string]string{}
	for name, vals := range r.Header {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-ms-") {
			headerNames = append(headerNames, lower)
			values[lower] = strings.Join(strings.Fields(strings.Join(vals, ",")), " ")
		}
	}
	sort.Strings(headerNames)
	var canonicalHeaders strings.Builder
	for _, name := range headerNames {
		canonicalHeaders.WriteString(name + ":" + values[name] + "\n")
	}
	contentLength := ""
	if r.ContentLength > 0 {
		contentLength = strconv.FormatInt(r.ContentLength, 10)
	}
	stringToSign := strings.Join([]string{
		r.Method,
		r.Header.Get("Content-Encoding"),
		r.Header.Get("Content-Language"),
		contentLength,
		r.Header.Get("Content-MD5"),
		r.Header.Get("Content-Type"),
		r.Header.Get("Date"),
		r.Header.Get("If-Modified-Since"),
		r.Header.Get("If-Match"),
		r.Header.Get("If-None-Match"),
		r.Header.Get("If-Unmodified-Since"),
		r.Header.Get("Range"),
	}, "\n") + "\n" + canonicalHeaders.String() + "/" + f.account + r.URL.Path
	decoded, err := base64.StdEncoding.DecodeString(f.key)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, decoded)
	_, _ = mac.Write([]byte(stringToSign))
	expected := "SharedKey " + f.account + ":" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return r.Header.Get("Authorization") == expected
}

func apiAzureError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `<?xml version="1.0" encoding="utf-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, message)
}

func (f *apiFakeAzure) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if !f.verify(r) {
		apiAzureError(w, http.StatusForbidden, "AuthenticationFailed", "Server failed to authenticate the request.")
		return
	}
	switch r.Method {
	case http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		f.blobs[r.URL.Path] = body
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		f.mu.Lock()
		content, ok := f.blobs[r.URL.Path]
		f.mu.Unlock()
		if !ok {
			apiAzureError(w, http.StatusNotFound, "BlobNotFound", "The specified blob does not exist.")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(content)
	case http.MethodHead:
		f.mu.Lock()
		content, ok := f.blobs[r.URL.Path]
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		f.mu.Lock()
		_, ok := f.blobs[r.URL.Path]
		if ok {
			delete(f.blobs, r.URL.Path)
		}
		f.mu.Unlock()
		if !ok {
			apiAzureError(w, http.StatusNotFound, "BlobNotFound", "The specified blob does not exist.")
			return
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		apiAzureError(w, http.StatusMethodNotAllowed, "UnsupportedHttpVerb", "method not allowed")
	}
}

func (f *apiFakeAzure) storedBlobs() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for path, content := range f.blobs {
		out[path] = string(content)
	}
	return out
}

func azureVolumePayload(name string, cfg map[string]any) map[string]any {
	base := map[string]any{
		"account_name": "myaccount",
		"account_key":  apiAzureAccountKey,
		"container":    "backups",
	}
	for k, v := range cfg {
		base[k] = v
	}
	return map[string]any{"name": name, "type": "azure", "config": base}
}

func TestAzureVolumeEncryptionRedactionAndConnection(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")
	srv, fake := newAPIFakeAzure(t, "myaccount", apiAzureAccountKey)
	dbPath := filepath.Join(e.dir, "test.db")

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		azureVolumePayload("Azure Backups", map[string]any{"prefix": "prod", "endpoint": srv.URL}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), apiAzureAccountKey) {
		t.Fatalf("volume response leaked secret: %s", raw)
	}
	vol := fieldObj(t, decodeObj(t, raw), "volume")
	volID := fieldStr(vol, "id")
	cfg := fieldObj(t, vol, "config")
	if v, ok := cfg["account_key"]; ok && v != "" {
		t.Fatalf("account_key should be redacted, got %v", v)
	}
	if fieldStr(cfg, "account_name") != "myaccount" || fieldStr(cfg, "container") != "backups" || fieldStr(cfg, "prefix") != "prod" {
		t.Fatalf("unexpected azure config: %v", cfg)
	}

	rawCfg := rawVolumeConfig(t, dbPath, volID)
	value, _ := rawCfg["account_key"].(string)
	if value == "" || value == apiAzureAccountKey || strings.Contains(value, apiAzureAccountKey) {
		t.Fatalf("account_key should be encrypted at rest, got %q", value)
	}
	stored, err := e.st.GetVolume(orgID, volID)
	if err != nil {
		t.Fatalf("get stored volume: %v", err)
	}
	if stored.Config["account_key"] != apiAzureAccountKey {
		t.Fatalf("stored account_key did not decrypt: %v", stored.Config)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/volumes", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if strings.Contains(string(raw), apiAzureAccountKey) {
		t.Fatalf("volume list leaked secret: %s", raw)
	}

	// Connection test writes, reads and deletes a probe blob.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("Azure test connection should succeed: %s", raw)
	}
	if blobs := fake.storedBlobs(); len(blobs) != 0 {
		t.Fatalf("probe blobs left behind: %v", blobs)
	}

	// Updating with a blank account key keeps the stored encrypted value.
	update := azureVolumePayload("Azure Renamed", map[string]any{
		"account_key": "", "prefix": "other", "endpoint": srv.URL,
	})
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, update, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if strings.Contains(string(raw), apiAzureAccountKey) {
		t.Fatalf("update response leaked secret: %s", raw)
	}
	rawCfg = rawVolumeConfig(t, dbPath, volID)
	value, _ = rawCfg["account_key"].(string)
	if value == "" || value == apiAzureAccountKey {
		t.Fatalf("updated account_key should remain encrypted at rest: %q", value)
	}
	stored, err = e.st.GetVolume(orgID, volID)
	if err != nil || stored.Config["account_key"] != apiAzureAccountKey {
		t.Fatalf("blank update should retain stored secret, err=%v config=%v", err, stored)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("test connection should still succeed with retained secret: %s", raw)
	}

	// Wrong credentials fail clearly without leaking any secret.
	wrongKey := base64.StdEncoding.EncodeToString([]byte("wrong-account-key"))
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes",
		azureVolumePayload("Wrong Key", map[string]any{
			"account_key": wrongKey, "endpoint": srv.URL,
		}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	badID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+badID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	failed := decodeObj(t, raw)
	if failed["success"] != false || !strings.Contains(fieldStr(failed, "message"), "403") {
		t.Fatalf("expected authentication failure, got %s", raw)
	}
	for _, leaked := range []string{apiAzureAccountKey, wrongKey, "wrong-account-key"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("failure message leaked %q: %s", leaked, raw)
		}
	}
}

func TestAzureVolumeValidation(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	base := func() map[string]any {
		return map[string]any{
			"account_name": "myaccount", "account_key": apiAzureAccountKey, "container": "backups",
		}
	}
	cases := []struct {
		name   string
		config map[string]any
	}{
		{"missing account_name", func() map[string]any { c := base(); delete(c, "account_name"); return c }()},
		{"blank account_name", func() map[string]any { c := base(); c["account_name"] = "   "; return c }()},
		{"missing account_key", func() map[string]any { c := base(); delete(c, "account_key"); return c }()},
		{"missing container", func() map[string]any { c := base(); delete(c, "container"); return c }()},
		{"account_name invalid chars", func() map[string]any { c := base(); c["account_name"] = "bad/name"; return c }()},
		{"account_key too long", func() map[string]any { c := base(); c["account_key"] = strings.Repeat("a", 1001); return c }()},
		{"container invalid chars", func() map[string]any { c := base(); c["container"] = "bad/name"; return c }()},
		{"prefix traversal", func() map[string]any { c := base(); c["prefix"] = "../escape"; return c }()},
		{"prefix absolute", func() map[string]any { c := base(); c["prefix"] = "/absolute"; return c }()},
		{"endpoint invalid scheme", func() map[string]any { c := base(); c["endpoint"] = "ftp://example.com"; return c }()},
		{"endpoint metadata host", func() map[string]any { c := base(); c["endpoint"] = "http://169.254.169.254"; return c }()},
		{"endpoint_suffix invalid", func() map[string]any { c := base(); c["endpoint_suffix"] = "bad/suffix"; return c }()},
		{"account_name not string", func() map[string]any { c := base(); c["account_name"] = 123; return c }()},
		{"invalid connection_string", func() map[string]any {
			return map[string]any{"connection_string": "AccountName=only", "container": "backups"}
		}()},
		{"SAS connection_string", func() map[string]any {
			return map[string]any{"connection_string": "AccountName=a;AccountKey=" + apiAzureAccountKey + ";SharedAccessSignature=tok", "container": "backups"}
		}()},
	}
	for _, tc := range cases {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
			"name": tc.name, "type": "azure", "config": tc.config,
		}, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// Minimal config is accepted, fields trimmed and defaults filled.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Minimal", "type": "azure", "config": map[string]any{
			"account_name": " myaccount ", "account_key": apiAzureAccountKey, "container": " backups ",
			"prefix": " prod/ ", "endpoint": "  ",
		},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	cfg := fieldObj(t, fieldObj(t, decodeObj(t, raw), "volume"), "config")
	if fieldStr(cfg, "account_name") != "myaccount" || fieldStr(cfg, "container") != "backups" {
		t.Fatalf("fields not trimmed: %v", cfg)
	}
	if fieldStr(cfg, "prefix") != "prod" || fieldStr(cfg, "endpoint_suffix") != "core.windows.net" {
		t.Fatalf("defaults not applied: %v", cfg)
	}
	if _, ok := cfg["endpoint"]; ok {
		t.Fatalf("blank endpoint should be omitted: %v", cfg)
	}

	// A connection string alone is accepted.
	conn := "DefaultEndpointsProtocol=https;AccountName=csaccount;AccountKey=" + apiAzureAccountKey + ";EndpointSuffix=core.windows.net"
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Connection string", "type": "azure", "config": map[string]any{
			"connection_string": conn, "container": "backups",
		},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), apiAzureAccountKey) {
		t.Fatalf("connection string response leaked account key: %s", raw)
	}
}

func TestAzureBackupRestoreVerifyAndDelete(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	srv, fake := newAPIFakeAzure(t, "myaccount", apiAzureAccountKey)

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		azureVolumePayload("Azure Backups", map[string]any{
			"prefix":   "prod",
			"endpoint": srv.URL,
		}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")

	dbPath := filepath.Join(e.dir, "azure-sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers",
		sqliteServerPayload("Azure SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srvInfo := fieldObj(t, decodeObj(t, raw), "server")
	serverID := fieldStr(srvInfo, "id")
	backupID := fieldStr(fieldObj(t, srvInfo, "backup"), "id")

	// Backup uploads the archive to the Azure container.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+serverID+"/backup",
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
	snapID := fieldStr(snaps[0].(map[string]any), "id")
	blobs := fake.storedBlobs()
	if len(blobs) != 1 {
		t.Fatalf("expected one Azure blob, got %v", blobs)
	}
	var stored []byte
	for path, content := range blobs {
		if !strings.HasPrefix(path, "/backups/prod/") {
			t.Fatalf("blob path %q missing container/prefix", path)
		}
		stored = []byte(content)
	}
	if len(stored) < 2 || stored[0] != 0x1f || stored[1] != 0x8b {
		t.Fatalf("stored archive is not a gzip file (len=%d)", len(stored))
	}

	// Snapshot download streams the same archive back from Azure.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if string(raw) != string(stored) {
		t.Fatalf("downloaded archive differs from Azure Blob content")
	}

	// Restore downloads the archive from Azure and restores the database.
	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     serverID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJobID := fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id")
	e.waitJob(admin, restoreJobID, model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore from Azure Blob did not restore data: count=%d", got)
	}

	// File verification finds the stored blob.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result := fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "files") != 1 || fieldInt(result, "missing_files") != 0 {
		t.Fatalf("unexpected verify result: %v", result)
	}

	// Deleting the snapshot removes the Azure blob.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	e.waitSnapshotDeleted(admin, snapID)
	if blobs := fake.storedBlobs(); len(blobs) != 0 {
		t.Fatalf("snapshot delete left Azure blobs: %v", blobs)
	}
}
