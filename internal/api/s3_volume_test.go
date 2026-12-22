package api_test

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"databasement/internal/model"
)

type apiFakeS3 struct {
	t         *testing.T
	bucket    string
	accessKey string
	secretKey string

	mu      sync.Mutex
	objects map[string][]byte
	methods []string
	paths   []string
}

func newAPIFakeS3(t *testing.T, bucket, accessKey, secretKey string) (*httptest.Server, *apiFakeS3) {
	t.Helper()
	fake := &apiFakeS3{
		t:         t,
		bucket:    bucket,
		accessKey: accessKey,
		secretKey: secretKey,
		objects:   map[string][]byte{},
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)
	return srv, fake
}

func (f *apiFakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var body []byte
	if r.Method == http.MethodPut {
		var err error
		body, err = io.ReadAll(r.Body)
		if err != nil {
			writeFakeS3Error(w, http.StatusInternalServerError, "InternalError", "read body failed")
			return
		}
	}
	if err := f.verifySignature(r, body); err != nil {
		f.t.Logf("rejected S3 request %s %s: %v", r.Method, r.URL.Path, err)
		writeFakeS3Error(w, http.StatusForbidden, "SignatureDoesNotMatch", "signature mismatch")
		return
	}
	prefix := "/" + f.bucket + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		writeFakeS3Error(w, http.StatusNotFound, "NoSuchBucket", "bucket not found")
		return
	}
	key := strings.TrimPrefix(r.URL.Path, prefix)
	if key == "" {
		writeFakeS3Error(w, http.StatusBadRequest, "InvalidRequest", "missing key")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods = append(f.methods, r.Method)
	f.paths = append(f.paths, r.URL.EscapedPath())
	switch r.Method {
	case http.MethodPut:
		f.objects[key] = body
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		data, ok := f.objects[key]
		if !ok {
			writeFakeS3Error(w, http.StatusNotFound, "NoSuchKey", "key not found")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	case http.MethodHead:
		if _, ok := f.objects[key]; !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		delete(f.objects, key)
		w.WriteHeader(http.StatusNoContent)
	default:
		writeFakeS3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func writeFakeS3Error(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>%s</Message></Error>", code, message)
}

func (f *apiFakeS3) verifySignature(r *http.Request, body []byte) error {
	auth := r.Header.Get("Authorization")
	const scheme = "AWS4-HMAC-SHA256 "
	if !strings.HasPrefix(auth, scheme) {
		return fmt.Errorf("missing SigV4 authorization")
	}
	fields := map[string]string{}
	for _, part := range strings.Split(strings.TrimPrefix(auth, scheme), ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			return fmt.Errorf("malformed authorization field %q", part)
		}
		fields[k] = v
	}
	credParts := strings.Split(fields["Credential"], "/")
	if len(credParts) != 5 {
		return fmt.Errorf("malformed credential scope %q", fields["Credential"])
	}
	accessKey, date, region, service, term := credParts[0], credParts[1], credParts[2], credParts[3], credParts[4]
	if accessKey != f.accessKey || region != "us-east-1" || service != "s3" || term != "aws4_request" {
		return fmt.Errorf("unexpected credential scope %q", fields["Credential"])
	}
	amzDate := r.Header.Get("X-Amz-Date")
	if len(amzDate) < 8 || amzDate[:8] != date {
		return fmt.Errorf("date %q does not match scope %q", amzDate, date)
	}
	payloadHash := r.Header.Get("X-Amz-Content-Sha256")
	sum := sha256.Sum256(body)
	if payloadHash != hex.EncodeToString(sum[:]) {
		return fmt.Errorf("payload hash mismatch")
	}
	signedHeaders := fields["SignedHeaders"]
	headerNames := strings.Split(signedHeaders, ";")
	sortedNames := append([]string(nil), headerNames...)
	sort.Strings(sortedNames)
	if strings.Join(sortedNames, ";") != signedHeaders {
		return fmt.Errorf("signed headers are not sorted: %q", signedHeaders)
	}
	var canonicalHeaders strings.Builder
	for _, name := range headerNames {
		value := ""
		if name == "host" {
			value = r.Host
		} else {
			value = strings.Join(r.Header.Values(http.CanonicalHeaderKey(name)), ",")
		}
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(strings.TrimSpace(value))
		canonicalHeaders.WriteByte('\n')
	}
	if r.URL.RawQuery != "" {
		return fmt.Errorf("unexpected query string")
	}
	canonicalRequest := strings.Join([]string{
		r.Method,
		r.URL.EscapedPath(),
		"",
		canonicalHeaders.String() + "\n",
		signedHeaders,
		payloadHash,
	}, "\n")
	reqSum := sha256.Sum256([]byte(canonicalRequest))
	scope := date + "/" + region + "/" + service + "/" + term
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(reqSum[:]),
	}, "\n")
	key := []byte("AWS4" + f.secretKey)
	for _, step := range []string{date, region, service, term} {
		key = fakeHMAC(key, step)
	}
	want := hex.EncodeToString(fakeHMAC(key, stringToSign))
	if !hmac.Equal([]byte(want), []byte(fields["Signature"])) {
		return fmt.Errorf("signature mismatch")
	}
	return nil
}

func fakeHMAC(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

func (f *apiFakeS3) objectCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}

func (f *apiFakeS3) objectKeys() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(f.objects))
	for key := range f.objects {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (f *apiFakeS3) object(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.objects[key]
	if !ok {
		return nil, false
	}
	return append([]byte(nil), data...), true
}

func (f *apiFakeS3) resetRequests() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods = nil
	f.paths = nil
}

func (f *apiFakeS3) requests() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.methods...), append([]string(nil), f.paths...)
}

func rawVolumeConfig(t *testing.T, dbPath, volumeID string) map[string]any {
	t.Helper()
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	defer db.Close()
	var raw string
	if err := db.QueryRow(`SELECT config FROM volumes WHERE id = ?`, volumeID).Scan(&raw); err != nil {
		t.Fatalf("query raw volume config: %v", err)
	}
	cfg := map[string]any{}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		t.Fatalf("decode raw volume config: %v", err)
	}
	return cfg
}

func s3VolumePayload(name, endpoint, bucket, prefix, accessKey, secret string) map[string]any {
	return map[string]any{
		"name": name,
		"type": "s3",
		"config": map[string]any{
			"bucket":                  bucket,
			"region":                  "us-east-1",
			"prefix":                  prefix,
			"access_key_id":           accessKey,
			"secret_access_key":       secret,
			"custom_endpoint":         endpoint,
			"use_path_style_endpoint": true,
		},
	}
}

func TestS3VolumeEncryptionRedactionAndConnection(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")
	const secret = "super-secret-s3-key"
	server, fake := newAPIFakeS3(t, "test-bucket", "test-access", secret)

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		s3VolumePayload("S3 Backups", server.URL, "test-bucket", "prod/daily", "test-access", secret), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("volume response leaked secret: %s", raw)
	}
	vol := fieldObj(t, decodeObj(t, raw), "volume")
	volID := fieldStr(vol, "id")
	cfg := fieldObj(t, vol, "config")
	if _, ok := cfg["secret_access_key"]; ok && cfg["secret_access_key"] != "" {
		t.Fatalf("secret_access_key should be redacted, got %v", cfg["secret_access_key"])
	}

	rawCfg := rawVolumeConfig(t, filepath.Join(e.dir, "test.db"), volID)
	encrypted, _ := rawCfg["secret_access_key"].(string)
	if encrypted == "" || encrypted == secret || strings.Contains(encrypted, secret) {
		t.Fatalf("secret should be encrypted at rest, got %q", encrypted)
	}
	stored, err := e.st.GetVolume(orgID, volID)
	if err != nil {
		t.Fatalf("get stored volume: %v", err)
	}
	if stored.Config["secret_access_key"] != secret {
		t.Fatalf("stored secret did not decrypt: %v", stored.Config["secret_access_key"])
	}

	// Connection test writes, reads and deletes a probe object.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("S3 test connection should succeed: %s", raw)
	}
	methods, paths := fake.requests()
	if strings.Join(methods, ",") != "PUT,GET,DELETE" {
		t.Fatalf("unexpected probe methods: %v", methods)
	}
	for _, p := range paths {
		if !strings.HasPrefix(p, "/test-bucket/prod/daily/.databasement-probe-") {
			t.Fatalf("probe object outside prefix: %q", p)
		}
	}
	if fake.objectCount() != 0 {
		t.Fatalf("probe object should be cleaned up")
	}

	// Updating with a blank secret keeps the stored encrypted secret.
	update := s3VolumePayload("S3 Renamed", server.URL, "test-bucket", "prod/weekly", "test-access", "")
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, update, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("update response leaked secret: %s", raw)
	}
	updatedCfg := fieldObj(t, fieldObj(t, decodeObj(t, raw), "volume"), "config")
	if v, ok := updatedCfg["secret_access_key"]; ok && v != "" {
		t.Fatalf("updated secret should stay redacted: %v", v)
	}
	rawCfg = rawVolumeConfig(t, filepath.Join(e.dir, "test.db"), volID)
	if rawCfg["secret_access_key"] == "" || rawCfg["secret_access_key"] == secret {
		t.Fatalf("updated secret should remain encrypted at rest: %v", rawCfg["secret_access_key"])
	}
	stored, err = e.st.GetVolume(orgID, volID)
	if err != nil || stored.Config["secret_access_key"] != secret {
		t.Fatalf("blank update should retain stored secret, err=%v secret=%v", err, stored)
	}
	fake.resetRequests()
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("test connection should still succeed with retained secret: %s", raw)
	}
	_, paths = fake.requests()
	for _, p := range paths {
		if !strings.HasPrefix(p, "/test-bucket/prod/weekly/.databasement-probe-") {
			t.Fatalf("updated prefix not applied: %q", p)
		}
	}

	// Wrong credentials fail with a clear message (the fake verifies signatures).
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes",
		s3VolumePayload("Wrong Secret", server.URL, "test-bucket", "", "test-access", "wrong-secret"), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	badID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+badID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	failed := decodeObj(t, raw)
	if failed["success"] != false || !strings.Contains(fieldStr(failed, "message"), "SignatureDoesNotMatch") {
		t.Fatalf("expected signature failure, got %s", raw)
	}

	// Wrong bucket fails clearly without touching another bucket.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes",
		s3VolumePayload("Wrong Bucket", server.URL, "missing-bucket", "", "test-access", secret), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	missingID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+missingID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	failed = decodeObj(t, raw)
	if failed["success"] != false || !strings.Contains(fieldStr(failed, "message"), "NoSuchBucket") {
		t.Fatalf("expected missing bucket failure, got %s", raw)
	}
}

func TestS3VolumeValidation(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	for _, key := range []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN", "AWS_SHARED_CREDENTIALS_FILE"} {
		t.Setenv(key, "")
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(e.dir, "no-credentials"))

	baseConfig := func() map[string]any {
		return map[string]any{
			"bucket":            "bucket",
			"region":            "us-east-1",
			"access_key_id":     "key",
			"secret_access_key": "secret",
		}
	}
	cases := []struct {
		name   string
		config map[string]any
	}{
		{"missing bucket", func() map[string]any { c := baseConfig(); delete(c, "bucket"); return c }()},
		{"bucket slash", func() map[string]any { c := baseConfig(); c["bucket"] = "bad/bucket"; return c }()},
		{"missing region", func() map[string]any { c := baseConfig(); delete(c, "region"); return c }()},
		{"only access key", func() map[string]any { c := baseConfig(); delete(c, "secret_access_key"); return c }()},
		{"only secret", func() map[string]any { c := baseConfig(); delete(c, "access_key_id"); return c }()},
		{"prefix traversal", func() map[string]any { c := baseConfig(); c["prefix"] = "../escape"; return c }()},
		{"bad endpoint scheme", func() map[string]any { c := baseConfig(); c["custom_endpoint"] = "ftp://example.com"; return c }()},
		{"metadata endpoint", func() map[string]any { c := baseConfig(); c["custom_endpoint"] = "http://169.254.169.254"; return c }()},
		{"bad path style", func() map[string]any { c := baseConfig(); c["use_path_style_endpoint"] = "maybe"; return c }()},
	}
	for _, tc := range cases {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
			"name": tc.name, "type": "s3", "config": tc.config,
		}, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// Credentials may be omitted to use the AWS default credential chain at runtime.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Env chain", "type": "s3", "config": map[string]any{"bucket": "bucket", "region": "us-east-1"},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if failed := decodeObj(t, raw); failed["success"] != false || !strings.Contains(fieldStr(failed, "message"), "no AWS credentials configured") {
		t.Fatalf("expected clear missing-credentials failure, got %s", raw)
	}
}

func TestS3BackupRestoreVerifyAndDelete(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	const secret = "backup-secret-s3-key"
	s3Srv, fake := newAPIFakeS3(t, "backup-bucket", "backup-access", secret)

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		s3VolumePayload("S3 Backups", s3Srv.URL, "backup-bucket", "backups", "backup-access", secret), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")

	dbPath := filepath.Join(e.dir, "s3-sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers",
		sqliteServerPayload("S3 SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")

	// Backup uploads the archive to S3.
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
	if fieldInt(snap, "file_size") <= 0 {
		t.Fatalf("snapshot missing file size: %v", snap)
	}
	keys := fake.objectKeys()
	if len(keys) != 1 || !strings.HasPrefix(keys[0], "backups/") {
		t.Fatalf("expected one object under prefix, got %v", keys)
	}
	stored, ok := fake.object(keys[0])
	if !ok || len(stored) < 2 || stored[0] != 0x1f || stored[1] != 0x8b {
		t.Fatalf("stored archive is not a gzip file (ok=%v len=%d)", ok, len(stored))
	}

	// Snapshot download streams the same archive back from S3.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if string(raw) != string(stored) {
		t.Fatalf("downloaded archive differs from S3 object")
	}

	// Restore downloads the archive from S3 and restores the database.
	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJobID := fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id")
	e.waitJob(admin, restoreJobID, model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore from S3 did not restore data: count=%d", got)
	}

	// File verification checks existence with HEAD.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result := fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "files") != 1 || fieldInt(result, "missing_files") != 0 {
		t.Fatalf("unexpected verify result: %v", result)
	}

	// Deleting the snapshot removes the S3 object.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fake.objectCount() != 0 {
		t.Fatalf("snapshot delete left S3 object: %v", fake.objectKeys())
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID, nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)
}
