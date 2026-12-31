package engine

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const testAzureAccountKey = "c3VwZXItc2VjcmV0LWFjY291bnQta2V5"

type fakeAzureServer struct {
	t       *testing.T
	account string
	key     string

	mu           sync.Mutex
	blobs        map[string][]byte
	deny         bool
	echoSecret   bool
	lastMethod   string
	lastPath     string
	lastAuth     string
	authFailures int
}

func newFakeAzureServer(t *testing.T, account, key string) (*httptest.Server, *fakeAzureServer) {
	t.Helper()
	fake := &fakeAzureServer{
		t:       t,
		account: account,
		key:     key,
		blobs:   map[string][]byte{},
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(srv.Close)
	return srv, fake
}

func azureErrorXML(code, message string) string {
	return fmt.Sprintf(`<?xml version="1.0" encoding="utf-8"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, message)
}

func writeAzureError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, azureErrorXML(code, message))
}

func (f *fakeAzureServer) verifySignature(r *http.Request, key string) bool {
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
	resource := "/" + f.account + r.URL.Path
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
	}, "\n") + "\n" + canonicalHeaders.String() + resource
	decoded, err := base64.StdEncoding.DecodeString(f.key)
	if err != nil {
		f.t.Errorf("fake azure key is not base64: %v", err)
		return false
	}
	mac := hmac.New(sha256.New, decoded)
	_, _ = mac.Write([]byte(stringToSign))
	expected := "SharedKey " + f.account + ":" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return r.Header.Get("Authorization") == expected
}

func (f *fakeAzureServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	deny := f.deny
	echo := f.echoSecret
	f.lastMethod = r.Method
	f.lastPath = r.URL.Path
	f.lastAuth = r.Header.Get("Authorization")
	fails := f.authFailures
	f.mu.Unlock()

	if deny || !f.verifySignature(r, f.key) {
		f.mu.Lock()
		f.authFailures++
		f.mu.Unlock()
		detail := "signature mismatch"
		if echo {
			detail = "key " + f.key + " rejected for " + r.Header.Get("Authorization")
		}
		writeAzureError(w, http.StatusForbidden, "AuthenticationFailed", detail)
		return
	}
	_ = fails

	// Strip an optional emulator account segment from the path.
	path := r.URL.Path
	if idx := strings.Index(path, "/"+f.account+"/"); idx >= 0 && strings.HasPrefix(path, "/"+f.account+"/"+f.account+"/") {
		path = strings.TrimPrefix(path, "/"+f.account)
	}
	switch r.Method {
	case http.MethodPut:
		if r.Header.Get("x-ms-blob-type") != "BlockBlob" {
			writeAzureError(w, http.StatusBadRequest, "InvalidHeaderValue", "x-ms-blob-type must be BlockBlob")
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeAzureError(w, http.StatusBadRequest, "InvalidInput", "read body failed")
			return
		}
		f.mu.Lock()
		f.blobs[path] = body
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		f.mu.Lock()
		content, ok := f.blobs[path]
		f.mu.Unlock()
		if !ok {
			writeAzureError(w, http.StatusNotFound, "BlobNotFound", "The specified blob does not exist.")
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(content)
	case http.MethodHead:
		f.mu.Lock()
		content, ok := f.blobs[path]
		f.mu.Unlock()
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(content)))
		w.WriteHeader(http.StatusOK)
	case http.MethodDelete:
		f.mu.Lock()
		_, ok := f.blobs[path]
		if ok {
			delete(f.blobs, path)
		}
		f.mu.Unlock()
		if !ok {
			writeAzureError(w, http.StatusNotFound, "BlobNotFound", "The specified blob does not exist.")
			return
		}
		w.WriteHeader(http.StatusAccepted)
	default:
		writeAzureError(w, http.StatusMethodNotAllowed, "UnsupportedHttpVerb", "method not allowed")
	}
}

func (f *fakeAzureServer) snapshot() map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for path, content := range f.blobs {
		out[path] = string(content)
	}
	return out
}

func azureTestVolume(endpoint string, extra map[string]any) VolumeConfig {
	cfg := map[string]any{
		"account_name":    "myaccount",
		"account_key":     testAzureAccountKey,
		"container":       "backups",
		"prefix":          "prod",
		"endpoint":        endpoint,
		"endpoint_suffix": "core.windows.net",
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return VolumeConfig{Name: "azure", Type: "azure", Config: cfg}
}

func TestAzureFilesystemConfigValidationAndFactory(t *testing.T) {
	srv, _ := newFakeAzureServer(t, "myaccount", testAzureAccountKey)
	deleteCases := []string{"account_name", "account_key", "container"}
	for _, key := range deleteCases {
		cfg := map[string]any{
			"account_name": "myaccount", "account_key": testAzureAccountKey, "container": "backups",
		}
		delete(cfg, key)
		if _, err := filesystemFor(VolumeConfig{Name: "azure", Type: "azure", Config: cfg}); err == nil {
			t.Fatalf("missing %s should be rejected", key)
		}
	}
	if _, err := filesystemFor(azureTestVolume(srv.URL, map[string]any{"account_key": "not-base64!"})); err == nil {
		t.Fatal("non-base64 account key should be rejected")
	}
	if _, err := filesystemFor(azureTestVolume(srv.URL, map[string]any{"prefix": "../escape"})); err == nil {
		t.Fatal("path traversal prefix should be rejected")
	}
	if _, err := filesystemFor(azureTestVolume(srv.URL, map[string]any{"container": "bad/name"})); err == nil {
		t.Fatal("container with slash should be rejected")
	}
	if _, err := filesystemFor(azureTestVolume("ftp://example.com", nil)); err == nil {
		t.Fatal("non-http endpoint should be rejected")
	}
	fs, err := filesystemFor(azureTestVolume(srv.URL, nil))
	if err != nil {
		t.Fatalf("filesystemFor(azure): %v", err)
	}
	if _, ok := fs.(*azureFilesystem); !ok {
		t.Fatalf("filesystemFor(azure) returned %T", fs)
	}
	if _, err := filesystemFor(VolumeConfig{Name: "unknown", Type: "mystery"}); err == nil {
		t.Fatal("unknown volume type should still be rejected")
	}

	// Connection string can supply the account name, key and endpoint.
	conn := "DefaultEndpointsProtocol=https;AccountName=csaccount;AccountKey=" + testAzureAccountKey + ";BlobEndpoint=" + srv.URL + ";EndpointSuffix=core.windows.net"
	info, err := ParseAzureConnectionString(conn)
	if err != nil {
		t.Fatalf("ParseAzureConnectionString: %v", err)
	}
	if info.AccountName != "csaccount" || info.AccountKey != testAzureAccountKey || info.Endpoint != srv.URL {
		t.Fatalf("unexpected connection info: %+v", info)
	}
	csVol := VolumeConfig{Name: "azure-cs", Type: "azure", Config: map[string]any{
		"connection_string": conn,
		"container":         "backups",
	}}
	if fs, err := filesystemFor(csVol); err != nil {
		t.Fatalf("filesystemFor(azure connection string): %v", err)
	} else if _, ok := fs.(*azureFilesystem); !ok {
		t.Fatalf("filesystemFor(azure connection string) returned %T", fs)
	}
	if _, err := ParseAzureConnectionString("AccountName=foo"); err == nil {
		t.Fatal("connection string without AccountKey should fail")
	}
	if _, err := ParseAzureConnectionString("AccountName=foo;AccountKey=bar;SharedAccessSignature=xyz"); err == nil {
		t.Fatal("SAS connection strings should be rejected")
	}
}

func TestAzureSignatureMatchesExpectedCanonicalString(t *testing.T) {
	fs := &azureFilesystem{
		opts: azureOptions{
			accountName:    "myaccount",
			accountKey:     testAzureAccountKey,
			container:      "backups",
			endpoint:       "https://myaccount.blob.core.windows.net",
			endpointSuffix: "core.windows.net",
		},
		key: []byte("super-secret-account-key"),
		now: func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	}
	req, err := http.NewRequest(http.MethodPut, "https://myaccount.blob.core.windows.net/backups/file.txt", strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = 5
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("x-ms-blob-type", "BlockBlob")
	if err := fs.signAzureRequest(req, 5); err != nil {
		t.Fatalf("signAzureRequest: %v", err)
	}
	if got := req.Header.Get("x-ms-date"); got != "Fri, 02 Jan 2026 03:04:05 GMT" {
		t.Fatalf("x-ms-date = %q", got)
	}
	if got := req.Header.Get("x-ms-version"); got != azureAPIVersion {
		t.Fatalf("x-ms-version = %q", got)
	}
	expectedStringToSign := "PUT\n\n\n5\n\napplication/octet-stream\n\n\n\n\n\n\n" +
		"x-ms-blob-type:BlockBlob\n" +
		"x-ms-date:Fri, 02 Jan 2026 03:04:05 GMT\n" +
		"x-ms-version:" + azureAPIVersion + "\n" +
		"/myaccount/backups/file.txt"
	mac := hmac.New(sha256.New, []byte("super-secret-account-key"))
	_, _ = mac.Write([]byte(expectedStringToSign))
	want := "SharedKey myaccount:" + base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("Authorization = %q, want %q", got, want)
	}
}

func TestAzureRoundTripExistsDeleteAndProbe(t *testing.T) {
	srv, fake := newFakeAzureServer(t, "devstoreaccount1", testAzureAccountKey)
	// Azurite-style endpoint includes the account name as a base path.
	fs, err := filesystemFor(azureTestVolume(srv.URL+"/devstoreaccount1", map[string]any{"account_name": "devstoreaccount1"}))
	if err != nil {
		t.Fatalf("filesystemFor: %v", err)
	}
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("hello azure"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "nested/file.txt"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	blobs := fake.snapshot()
	if len(blobs) != 1 {
		t.Fatalf("expected 1 blob, got %v", blobs)
	}
	wantPath := "/devstoreaccount1/backups/prod/nested/file.txt"
	if got := blobs[wantPath]; got != "hello azure" {
		t.Fatalf("stored blob %s = %q (blobs=%v)", wantPath, got, blobs)
	}
	if exists, err := fs.Exists(ctx, "nested/file.txt"); err != nil || !exists {
		t.Fatalf("Exists present: exists=%v err=%v", exists, err)
	}
	if exists, err := fs.Exists(ctx, "missing.txt"); err != nil || exists {
		t.Fatalf("Exists missing: exists=%v err=%v", exists, err)
	}
	dst := filepath.Join(t.TempDir(), "downloaded.txt")
	if err := fs.GetFile(ctx, "nested/file.txt", dst); err != nil {
		t.Fatalf("GetFile: %v", err)
	}
	data, err := os.ReadFile(dst)
	if err != nil || string(data) != "hello azure" {
		t.Fatalf("downloaded content = %q err=%v", data, err)
	}
	reader, err := fs.OpenReader(ctx, "nested/file.txt")
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	streamed, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(streamed) != "hello azure" {
		t.Fatalf("streamed content = %q err=%v", streamed, err)
	}
	if _, err := fs.OpenReader(ctx, "missing.txt"); err == nil {
		t.Fatal("OpenReader on missing blob should fail")
	}
	if _, err := fs.OpenReader(ctx, "../escape.txt"); err == nil {
		t.Fatal("OpenReader should reject path traversal")
	}

	// Overwriting an existing blob replaces its content.
	if err := os.WriteFile(src, []byte("updated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "nested/file.txt"); err != nil {
		t.Fatalf("PutFile update: %v", err)
	}
	blobs = fake.snapshot()
	if len(blobs) != 1 || blobs[wantPath] != "updated" {
		t.Fatalf("update should replace blob, got %v", blobs)
	}

	if err := fs.DeleteFile(ctx, "missing.txt"); err != nil {
		t.Fatalf("DeleteFile missing: %v", err)
	}
	if err := fs.DeleteFile(ctx, "nested/file.txt"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if blobs = fake.snapshot(); len(blobs) != 0 {
		t.Fatalf("blob was not deleted: %v", blobs)
	}

	if err := fs.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	if blobs = fake.snapshot(); len(blobs) != 0 {
		t.Fatalf("probe blobs left behind: %v", blobs)
	}
	fake.mu.Lock()
	failures := fake.authFailures
	fake.mu.Unlock()
	if failures != 0 {
		t.Fatalf("expected all requests to be signed correctly, got %d auth failures", failures)
	}
}

func TestAzureAuthFailureDoesNotLeakAccountKey(t *testing.T) {
	srv, fake := newFakeAzureServer(t, "myaccount", testAzureAccountKey)
	fake.mu.Lock()
	fake.deny = true
	fake.echoSecret = true
	fake.mu.Unlock()
	fs, err := filesystemFor(azureTestVolume(srv.URL, nil))
	if err != nil {
		t.Fatalf("filesystemFor: %v", err)
	}
	err = fs.TestConnection(context.Background())
	if err == nil {
		t.Fatal("expected authentication failure")
	}
	msg := err.Error()
	if !strings.Contains(msg, "403") || !strings.Contains(msg, "AuthenticationFailed") {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, leaked := range []string{testAzureAccountKey, base64.StdEncoding.EncodeToString([]byte("super-secret-account-key"))} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("error leaked account key: %s", msg)
		}
	}
}
