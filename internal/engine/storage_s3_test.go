package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeS3Request struct {
	method     string
	escapedURI string
	auth       string
	token      string
}

type fakeS3Server struct {
	t           *testing.T
	bucket      string
	accessKeyID string
	denyPuts    bool

	mu       sync.Mutex
	objects  map[string][]byte
	requests []fakeS3Request
}

func newFakeS3Server(t *testing.T, bucket, accessKeyID string) (*httptest.Server, *fakeS3Server) {
	t.Helper()
	fake := &fakeS3Server{
		t:           t,
		bucket:      bucket,
		accessKeyID: accessKeyID,
		objects:     map[string][]byte{},
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(srv.Close)
	return srv, fake
}

func (f *fakeS3Server) serveHTTP(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Get("Authorization")
	f.mu.Lock()
	f.requests = append(f.requests, fakeS3Request{
		method:     r.Method,
		escapedURI: r.URL.EscapedPath(),
		auth:       auth,
		token:      r.Header.Get("X-Amz-Security-Token"),
	})
	f.mu.Unlock()

	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential="+f.accessKeyID+"/") {
		s3ErrorXML(w, http.StatusForbidden, "AccessDenied", "invalid authorization")
		return
	}
	prefix := "/" + f.bucket + "/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		s3ErrorXML(w, http.StatusNotFound, "NoSuchBucket", "bucket not found")
		return
	}
	key := strings.TrimPrefix(r.URL.Path, prefix)
	if key == "" {
		s3ErrorXML(w, http.StatusBadRequest, "InvalidRequest", "missing key")
		return
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	switch r.Method {
	case http.MethodPut:
		if f.denyPuts {
			s3ErrorXML(w, http.StatusForbidden, "AccessDenied", "access denied")
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil {
			s3ErrorXML(w, http.StatusInternalServerError, "InternalError", "read body failed")
			return
		}
		f.objects[key] = data
		w.WriteHeader(http.StatusOK)
	case http.MethodGet:
		data, ok := f.objects[key]
		if !ok {
			s3ErrorXML(w, http.StatusNotFound, "NoSuchKey", "key not found")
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
		s3ErrorXML(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not allowed")
	}
}

func s3ErrorXML(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, "<Error><Code>%s</Code><Message>%s</Message></Error>", code, message)
}

func (f *fakeS3Server) object(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.objects[key]
	return data, ok
}

func (f *fakeS3Server) objectCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}

func (f *fakeS3Server) requestSnapshot() []fakeS3Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeS3Request, len(f.requests))
	copy(out, f.requests)
	return out
}

func clearAWSEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN",
		"AWS_SHARED_CREDENTIALS_FILE", "AWS_PROFILE", "AWS_DEFAULT_PROFILE",
	} {
		t.Setenv(key, "")
	}
}

func s3TestVolume(endpoint string, extra map[string]any) VolumeConfig {
	cfg := map[string]any{
		"bucket":                  "test-bucket",
		"region":                  "us-west-2",
		"prefix":                  "backups/daily",
		"access_key_id":           "AKIAEXAMPLE",
		"secret_access_key":       "example-secret-key",
		"custom_endpoint":         endpoint,
		"use_path_style_endpoint": true,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return VolumeConfig{Name: "S3 Test", Type: "s3", Config: cfg}
}

func TestS3FilesystemOperationsWithFakeServer(t *testing.T) {
	clearAWSEnv(t)
	server, fake := newFakeS3Server(t, "test-bucket", "AKIAEXAMPLE")
	vol := s3TestVolume(server.URL, nil)
	fs, err := newS3Filesystem(vol)
	if err != nil {
		t.Fatalf("newS3Filesystem: %v", err)
	}

	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "source.bin")
	payload := []byte("archive payload")
	if err := os.WriteFile(src, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "db/file name.sql.gz"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	wantKey := "backups/daily/db/file name.sql.gz"
	stored, ok := fake.object(wantKey)
	if !ok || string(stored) != string(payload) {
		t.Fatalf("stored object mismatch: ok=%v data=%q", ok, stored)
	}

	for _, req := range fake.requestSnapshot() {
		if !strings.HasPrefix(req.auth, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/") {
			t.Fatalf("request missing SigV4 authorization: %+v", req)
		}
		if !strings.Contains(req.auth, "/us-west-2/s3/aws4_request") {
			t.Fatalf("request signed for wrong scope: %s", req.auth)
		}
	}
	if got := fake.requestSnapshot()[0].escapedURI; got != "/test-bucket/backups/daily/db/file%20name.sql.gz" {
		t.Fatalf("PUT path was not path-style/encoded: %q", got)
	}

	exists, err := fs.Exists(ctx, "db/file name.sql.gz")
	if err != nil || !exists {
		t.Fatalf("Exists existing: exists=%v err=%v", exists, err)
	}
	exists, err = fs.Exists(ctx, "missing.bin")
	if err != nil || exists {
		t.Fatalf("Exists missing: exists=%v err=%v", exists, err)
	}

	dest := filepath.Join(t.TempDir(), "dest.bin")
	if err := fs.GetFile(ctx, "db/file name.sql.gz", dest); err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(payload) {
		t.Fatalf("downloaded mismatch: err=%v data=%q", err, got)
	}

	reader, err := fs.OpenReader(ctx, "db/file name.sql.gz")
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	streamed, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(streamed) != string(payload) {
		t.Fatalf("stream mismatch: err=%v data=%q", err, streamed)
	}

	if err := fs.DeleteFile(ctx, "db/file name.sql.gz"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if fake.objectCount() != 0 {
		t.Fatalf("object should be deleted")
	}
	if err := fs.DeleteFile(ctx, "db/file name.sql.gz"); err != nil {
		t.Fatalf("deleting a missing object should be a no-op: %v", err)
	}

	if _, err := fs.OpenReader(ctx, "missing.bin"); err == nil || !strings.Contains(err.Error(), "NoSuchKey") {
		t.Fatalf("expected NoSuchKey error, got %v", err)
	}
}

func TestS3FilesystemTestConnection(t *testing.T) {
	clearAWSEnv(t)
	server, fake := newFakeS3Server(t, "test-bucket", "AKIAEXAMPLE")
	fs, err := newS3Filesystem(s3TestVolume(server.URL, nil))
	if err != nil {
		t.Fatalf("newS3Filesystem: %v", err)
	}
	if err := fs.TestConnection(context.Background()); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	if fake.objectCount() != 0 {
		t.Fatalf("probe object should be cleaned up")
	}
	var methods []string
	for _, req := range fake.requestSnapshot() {
		methods = append(methods, req.method)
	}
	if got := strings.Join(methods, ","); got != "PUT,GET,DELETE" {
		t.Fatalf("unexpected probe request sequence: %s", got)
	}

	denied, deniedFake := newFakeS3Server(t, "test-bucket", "AKIAEXAMPLE")
	deniedFake.denyPuts = true
	deniedFS, err := newS3Filesystem(s3TestVolume(denied.URL, nil))
	if err != nil {
		t.Fatalf("newS3Filesystem denied: %v", err)
	}
	err = deniedFS.TestConnection(context.Background())
	if err == nil || !strings.Contains(err.Error(), "bucket is not writable") || !strings.Contains(err.Error(), "AccessDenied") {
		t.Fatalf("expected clear write failure, got %v", err)
	}
}

func TestS3OptionsValidation(t *testing.T) {
	clearAWSEnv(t)
	valid := func(overrides map[string]any) VolumeConfig {
		cfg := map[string]any{
			"bucket":                  "bucket",
			"region":                  "eu-central-1",
			"access_key_id":           "key",
			"secret_access_key":       "secret",
			"use_path_style_endpoint": false,
		}
		for k, v := range overrides {
			if v == nil {
				delete(cfg, k)
			} else {
				cfg[k] = v
			}
		}
		return VolumeConfig{Name: "S3", Type: "s3", Config: cfg}
	}

	opts, err := s3OptionsFromVolume(valid(nil))
	if err != nil {
		t.Fatalf("valid options rejected: %v", err)
	}
	if opts.region != "eu-central-1" || opts.roleSessionName != defaultRoleSession || opts.pathStyle {
		t.Fatalf("unexpected options: %+v", opts)
	}

	stringBool, err := s3OptionsFromVolume(valid(map[string]any{"use_path_style_endpoint": "true", "region": ""}))
	if err != nil {
		t.Fatalf("string bool rejected: %v", err)
	}
	if !stringBool.pathStyle || stringBool.region != "us-east-1" {
		t.Fatalf("expected path style true and default region: %+v", stringBool)
	}

	invalid := []struct {
		name string
		vol  VolumeConfig
	}{
		{"missing bucket", valid(map[string]any{"bucket": ""})},
		{"bucket with slash", valid(map[string]any{"bucket": "bad/bucket"})},
		{"prefix traversal", valid(map[string]any{"prefix": "../escape"})},
		{"prefix backslash", valid(map[string]any{"prefix": `a\b`})},
		{"prefix absolute", valid(map[string]any{"prefix": "/abs"})},
		{"prefix null", valid(map[string]any{"prefix": "a\x00b"})},
		{"prefix too long", valid(map[string]any{"prefix": strings.Repeat("a", 256)})},
		{"endpoint scheme", valid(map[string]any{"custom_endpoint": "ftp://example.com"})},
		{"endpoint missing host", valid(map[string]any{"custom_endpoint": "https://"})},
		{"endpoint encoded host", valid(map[string]any{"custom_endpoint": "https://exa%6dple.com"})},
		{"sts scheme", valid(map[string]any{"sts_endpoint": "file:///tmp/sts"})},
		{"bad path style", valid(map[string]any{"use_path_style_endpoint": "maybe"})},
	}
	for _, tc := range invalid {
		if _, err := s3OptionsFromVolume(tc.vol); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
	}

	fs, err := newS3Filesystem(valid(map[string]any{"region": "us-east-1"}))
	if err != nil {
		t.Fatalf("newS3Filesystem: %v", err)
	}
	u, err := fs.objectURL("a b/c+d")
	if err != nil {
		t.Fatalf("objectURL: %v", err)
	}
	if u.Host != "bucket.s3.us-east-1.amazonaws.com" || u.Scheme != "https" {
		t.Fatalf("unexpected virtual-host URL: %s", u)
	}
	if got := u.EscapedPath(); got != "/a%20b/c%2Bd" {
		t.Fatalf("unexpected escaped key path: %q", got)
	}

	pathFS, err := newS3Filesystem(valid(map[string]any{
		"custom_endpoint":         "http://localhost:9000/proxy/",
		"use_path_style_endpoint": true,
	}))
	if err != nil {
		t.Fatalf("newS3Filesystem path style: %v", err)
	}
	u, err = pathFS.objectURL("dir/file name")
	if err != nil {
		t.Fatalf("objectURL path style: %v", err)
	}
	if u.Host != "localhost:9000" || u.EscapedPath() != "/proxy/bucket/dir/file%20name" {
		t.Fatalf("unexpected path-style URL: %s (escaped %q)", u, u.EscapedPath())
	}
}

func TestResolveAWSCredentialsFallbackChain(t *testing.T) {
	clearAWSEnv(t)
	missingFile := filepath.Join(t.TempDir(), "missing")
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", missingFile)

	if _, err := resolveAWSCredentials("", ""); err == nil || !strings.Contains(err.Error(), "no AWS credentials configured") {
		t.Fatalf("expected no-credentials error, got %v", err)
	}
	if _, err := resolveAWSCredentials("only-key", ""); err == nil {
		t.Fatal("partial explicit credentials should fail")
	}
	creds, err := resolveAWSCredentials("explicit-key", "explicit-secret")
	if err != nil || creds.AccessKeyID != "explicit-key" || creds.SecretAccessKey != "explicit-secret" {
		t.Fatalf("explicit credentials mismatch: %+v err=%v", creds, err)
	}

	t.Setenv("AWS_ACCESS_KEY_ID", "env-key")
	if _, err := resolveAWSCredentials("", ""); err == nil || !strings.Contains(err.Error(), "both be set") {
		t.Fatalf("partial env credentials should fail, got %v", err)
	}
	t.Setenv("AWS_SECRET_ACCESS_KEY", "env-secret")
	t.Setenv("AWS_SESSION_TOKEN", "env-token")
	creds, err = resolveAWSCredentials("", "")
	if err != nil || creds.AccessKeyID != "env-key" || creds.SecretAccessKey != "env-secret" || creds.SessionToken != "env-token" {
		t.Fatalf("env credentials mismatch: %+v err=%v", creds, err)
	}

	clearAWSEnv(t)
	credFile := filepath.Join(t.TempDir(), "credentials")
	content := "[default]\naws_access_key_id = default-key\naws_secret_access_key = default-secret\n\n[work]\naws_access_key_id = work-key\naws_secret_access_key = work-secret\naws_session_token = work-token\n"
	if err := os.WriteFile(credFile, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credFile)
	creds, err = resolveAWSCredentials("", "")
	if err != nil || creds.AccessKeyID != "default-key" || creds.SecretAccessKey != "default-secret" {
		t.Fatalf("default profile mismatch: %+v err=%v", creds, err)
	}
	t.Setenv("AWS_PROFILE", "work")
	creds, err = resolveAWSCredentials("", "")
	if err != nil || creds.AccessKeyID != "work-key" || creds.SessionToken != "work-token" {
		t.Fatalf("AWS_PROFILE mismatch: %+v err=%v", creds, err)
	}
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_DEFAULT_PROFILE", "work")
	creds, err = resolveAWSCredentials("", "")
	if err != nil || creds.AccessKeyID != "work-key" {
		t.Fatalf("AWS_DEFAULT_PROFILE mismatch: %+v err=%v", creds, err)
	}
	t.Setenv("AWS_DEFAULT_PROFILE", "absent")
	if _, err := resolveAWSCredentials("", ""); err == nil || !strings.Contains(err.Error(), "no AWS credentials configured") {
		t.Fatalf("missing profile should report no credentials, got %v", err)
	}
}

func TestS3AssumeRole(t *testing.T) {
	clearAWSEnv(t)
	var mu sync.Mutex
	var stsRequests []string
	var stsAuth string
	var stsToken string
	sts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		stsRequests = append(stsRequests, string(data))
		stsAuth = r.Header.Get("Authorization")
		mu.Unlock()
		w.Header().Set("Content-Type", "text/xml")
		_, _ = io.WriteString(w, `<AssumeRoleResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/">
<AssumeRoleResult><Credentials>
<AccessKeyId>ASIA_TEMP</AccessKeyId>
<SecretAccessKey>temp-secret</SecretAccessKey>
<SessionToken>temp-token</SessionToken>
<Expiration>2030-01-01T00:00:00Z</Expiration>
</Credentials></AssumeRoleResult></AssumeRoleResponse>`)
	}))
	defer sts.Close()

	server, fake := newFakeS3Server(t, "test-bucket", "ASIA_TEMP")
	vol := s3TestVolume(server.URL, map[string]any{
		"access_key_id":     "BASEKEY",
		"secret_access_key": "base-secret",
		"custom_role_arn":   "arn:aws:iam::123456789012:role/backups",
		"role_session_name": "databasement-test",
		"sts_endpoint":      sts.URL,
	})
	fs, err := newS3Filesystem(vol)
	if err != nil {
		t.Fatalf("newS3Filesystem with role: %v", err)
	}
	if fs.creds.AccessKeyID != "ASIA_TEMP" || fs.creds.SecretAccessKey != "temp-secret" || fs.creds.SessionToken != "temp-token" {
		t.Fatalf("assumed credentials not applied: %+v", fs.creds)
	}

	src := filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(src, []byte("role data"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(context.Background(), src, "role.bin"); err != nil {
		t.Fatalf("PutFile with assumed role: %v", err)
	}
	reqs := fake.requestSnapshot()
	if len(reqs) != 1 {
		t.Fatalf("expected one S3 request, got %d", len(reqs))
	}
	if !strings.Contains(reqs[0].auth, "Credential=ASIA_TEMP/") || reqs[0].token != "temp-token" {
		t.Fatalf("S3 request did not use temporary credentials: %+v", reqs[0])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(stsRequests) != 1 {
		t.Fatalf("expected one STS request, got %d", len(stsRequests))
	}
	form := stsRequests[0]
	for _, want := range []string{
		"Action=AssumeRole",
		"Version=2011-06-15",
		"RoleArn=arn%3Aaws%3Aiam%3A%3A123456789012%3Arole%2Fbackups",
		"RoleSessionName=databasement-test",
	} {
		if !strings.Contains(form, want) {
			t.Fatalf("STS form missing %q: %s", want, form)
		}
	}
	if !strings.Contains(stsAuth, "Credential=BASEKEY/") || !strings.Contains(stsAuth, "/sts/aws4_request") {
		t.Fatalf("STS request was not signed correctly: %s", stsAuth)
	}

	denied := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s3ErrorXML(w, http.StatusForbidden, "AccessDenied", "not allowed to assume role")
	}))
	defer denied.Close()
	failedVol := s3TestVolume(server.URL, map[string]any{
		"sts_endpoint":      denied.URL,
		"custom_role_arn":   "arn:aws:iam::123456789012:role/denied",
		"role_session_name": "denied-session",
	})
	if _, err := newS3Filesystem(failedVol); err == nil || !strings.Contains(err.Error(), "STS AssumeRole failed") {
		t.Fatalf("expected STS failure, got %v", err)
	}
}

func TestSignAWSRequestDeterministic(t *testing.T) {
	clearAWSEnv(t)
	fs, err := newS3Filesystem(VolumeConfig{Name: "S3", Type: "s3", Config: map[string]any{
		"bucket":                  "examplebucket",
		"region":                  "us-east-1",
		"access_key_id":           "AKIAIOSFODNN7EXAMPLE",
		"secret_access_key":       "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		"custom_endpoint":         "https://s3.amazonaws.com",
		"use_path_style_endpoint": false,
	}})
	if err != nil {
		t.Fatalf("newS3Filesystem: %v", err)
	}
	fs.now = func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }
	u, err := fs.objectURL("test.txt")
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, u.String(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := signAWSRequest(req, emptyPayloadSHA256, "us-east-1", "s3", fs.creds, fs.now(), nil); err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("X-Amz-Date"); got != "20130524T000000Z" {
		t.Fatalf("unexpected amz date: %q", got)
	}
	auth := req.Header.Get("Authorization")
	wantPrefix := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=host;x-amz-content-sha256;x-amz-date, Signature="
	if !strings.HasPrefix(auth, wantPrefix) || len(auth) != len(wantPrefix)+64 {
		t.Fatalf("unexpected authorization header: %s", auth)
	}
}
