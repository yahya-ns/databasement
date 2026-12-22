package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
)

type fakeGDriveFile struct {
	id      string
	name    string
	parent  string
	content []byte
}

type fakeGDriveServer struct {
	t                *testing.T
	clientID         string
	clientSecret     string
	refreshToken     string
	accessToken      string
	denyToken        bool
	echoSecrets      bool
	deleteReturns404 bool

	mu            sync.Mutex
	tokenRequests int
	files         map[string]*fakeGDriveFile
	nextID        int
	methods       []string
}

func newFakeGDriveServer(t *testing.T, clientID, clientSecret, refreshToken string) (*httptest.Server, *fakeGDriveServer) {
	t.Helper()
	fake := &fakeGDriveServer{
		t:            t,
		clientID:     clientID,
		clientSecret: clientSecret,
		refreshToken: refreshToken,
		accessToken:  "fake-access-token",
		files:        map[string]*fakeGDriveFile{},
	}
	srv := httptest.NewServer(http.HandlerFunc(fake.serveHTTP))
	t.Cleanup(srv.Close)
	return srv, fake
}

func (f *fakeGDriveServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/token":
		f.serveToken(w, r)
	case strings.HasPrefix(r.URL.Path, "/drive/v3/"):
		f.serveDrive(w, r)
	case strings.HasPrefix(r.URL.Path, "/upload/drive/v3/"):
		f.serveUpload(w, r)
	default:
		http.NotFound(w, r)
	}
}

func gdriveJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"error":{"code":%d,"message":%q}}`, status, message)
}

func (f *fakeGDriveServer) serveToken(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.tokenRequests++
	f.mu.Unlock()
	valid := !f.denyToken &&
		r.Form.Get("grant_type") == "refresh_token" &&
		r.Form.Get("client_id") == f.clientID &&
		r.Form.Get("client_secret") == f.clientSecret &&
		r.Form.Get("refresh_token") == f.refreshToken
	if !valid {
		detail := "invalid refresh token"
		if f.echoSecrets {
			detail = "bad credentials " + r.Form.Get("client_secret") + " " + r.Form.Get("refresh_token")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = fmt.Fprintf(w, `{"error":"invalid_grant","error_description":%q}`, detail)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"access_token":%q,"expires_in":3600,"token_type":"Bearer"}`, f.accessToken)
}

var (
	gdriveNameQuery   = regexp.MustCompile(`name = '((?:\\.|[^'])*)'`)
	gdriveParentQuery = regexp.MustCompile(`'([^']*)' in parents`)
)

func unescapeDriveQuery(value string) string {
	value = strings.ReplaceAll(value, `\'`, `'`)
	return strings.ReplaceAll(value, `\\`, `\`)
}

func (f *fakeGDriveServer) authorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") != "Bearer "+f.accessToken {
		gdriveJSONError(w, http.StatusUnauthorized, "missing or invalid bearer token")
		return false
	}
	return true
}

func (f *fakeGDriveServer) serveDrive(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	f.mu.Lock()
	f.methods = append(f.methods, r.Method)
	f.mu.Unlock()
	rest := strings.TrimPrefix(r.URL.Path, "/drive/v3/")
	if rest == "files" && r.Method == http.MethodGet {
		f.serveList(w, r)
		return
	}
	id := strings.TrimPrefix(rest, "files/")
	f.mu.Lock()
	defer f.mu.Unlock()
	file, ok := f.files[id]
	if !ok {
		gdriveJSONError(w, http.StatusNotFound, "File not found")
		return
	}
	switch r.Method {
	case http.MethodGet:
		if r.URL.Query().Get("alt") == "media" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(file.content)
			return
		}
		gdriveJSONError(w, http.StatusBadRequest, "unsupported request")
	case http.MethodDelete:
		if f.deleteReturns404 {
			gdriveJSONError(w, http.StatusNotFound, "File not found")
			return
		}
		delete(f.files, id)
		w.WriteHeader(http.StatusNoContent)
	default:
		gdriveJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (f *fakeGDriveServer) serveList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	nameMatch := gdriveNameQuery.FindStringSubmatch(q)
	if len(nameMatch) != 2 {
		gdriveJSONError(w, http.StatusBadRequest, "missing name query")
		return
	}
	name := unescapeDriveQuery(nameMatch[1])
	parent := ""
	if pm := gdriveParentQuery.FindStringSubmatch(q); len(pm) == 2 {
		parent = pm[1]
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	files := []map[string]string{}
	for _, file := range f.files {
		if file.name != name {
			continue
		}
		if parent != "" && file.parent != parent {
			continue
		}
		files = append(files, map[string]string{"id": file.id, "name": file.name})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"files": files})
}

func (f *fakeGDriveServer) parseMultipart(r *http.Request) (map[string]any, []byte, error) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "multipart/related" {
		return nil, nil, fmt.Errorf("unexpected content type %q", r.Header.Get("Content-Type"))
	}
	reader := multipart.NewReader(r.Body, params["boundary"])
	metaPart, err := reader.NextPart()
	if err != nil {
		return nil, nil, err
	}
	metaData, err := io.ReadAll(metaPart)
	if err != nil {
		return nil, nil, err
	}
	contentPart, err := reader.NextPart()
	if err != nil {
		return nil, nil, err
	}
	content, err := io.ReadAll(contentPart)
	if err != nil {
		return nil, nil, err
	}
	meta := map[string]any{}
	if err := json.Unmarshal(metaData, &meta); err != nil {
		return nil, nil, err
	}
	return meta, content, nil
}

func (f *fakeGDriveServer) serveUpload(w http.ResponseWriter, r *http.Request) {
	if !f.authorized(w, r) {
		return
	}
	meta, content, err := f.parseMultipart(r)
	if err != nil {
		gdriveJSONError(w, http.StatusBadRequest, "invalid multipart upload: "+err.Error())
		return
	}
	name, _ := meta["name"].(string)
	if name == "" {
		gdriveJSONError(w, http.StatusBadRequest, "missing name")
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.methods = append(f.methods, r.Method)
	rest := strings.TrimPrefix(r.URL.Path, "/upload/drive/v3/")
	if r.Method == http.MethodPatch {
		id := strings.TrimPrefix(rest, "files/")
		file, ok := f.files[id]
		if !ok {
			gdriveJSONError(w, http.StatusNotFound, "File not found")
			return
		}
		file.name = name
		file.content = content
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
		return
	}
	if r.Method != http.MethodPost || rest != "files" {
		gdriveJSONError(w, http.StatusNotFound, "unknown upload endpoint")
		return
	}
	parent := ""
	if parents, ok := meta["parents"].([]any); ok && len(parents) > 0 {
		parent, _ = parents[0].(string)
	}
	f.nextID++
	id := fmt.Sprintf("file-%d", f.nextID)
	f.files[id] = &fakeGDriveFile{id: id, name: name, parent: parent, content: content}
	w.Header().Set("Content-Type", "application/json")
	_, _ = fmt.Fprintf(w, `{"id":%q}`, id)
}

func (f *fakeGDriveServer) snapshot() (map[string]fakeGDriveFile, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	files := map[string]fakeGDriveFile{}
	for id, file := range f.files {
		files[id] = *file
	}
	return files, f.tokenRequests
}

func withGDriveEndpoints(t *testing.T, srv *httptest.Server) {
	t.Helper()
	oldToken, oldAPI, oldUpload := GDriveTokenURL, GDriveAPIBaseURL, GDriveUploadBaseURL
	GDriveTokenURL = srv.URL + "/token"
	GDriveAPIBaseURL = srv.URL + "/drive/v3"
	GDriveUploadBaseURL = srv.URL + "/upload/drive/v3"
	t.Cleanup(func() {
		GDriveTokenURL, GDriveAPIBaseURL, GDriveUploadBaseURL = oldToken, oldAPI, oldUpload
	})
}

func gdriveTestVolume(extra map[string]any) VolumeConfig {
	cfg := map[string]any{
		"client_id":     "client-id",
		"client_secret": "super-secret-client",
		"refresh_token": "super-secret-refresh",
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return VolumeConfig{Name: "gdrive", Type: "gdrive", Config: cfg}
}

func TestGDriveFilesystemConfigValidationAndFactory(t *testing.T) {
	srv, _ := newFakeGDriveServer(t, "client-id", "super-secret-client", "super-secret-refresh")
	withGDriveEndpoints(t, srv)
	for _, key := range []string{"client_id", "client_secret", "refresh_token"} {
		cfg := map[string]any{
			"client_id": "client-id", "client_secret": "secret", "refresh_token": "token",
		}
		delete(cfg, key)
		if _, err := filesystemFor(VolumeConfig{Name: "gdrive", Type: "gdrive", Config: cfg}); err == nil {
			t.Fatalf("missing %s should be rejected", key)
		}
	}
	if _, err := filesystemFor(gdriveTestVolume(map[string]any{"folder_id": "bad/folder"})); err == nil {
		t.Fatal("folder_id with invalid characters should be rejected")
	}
	fs, err := filesystemFor(gdriveTestVolume(nil))
	if err != nil {
		t.Fatalf("filesystemFor(gdrive): %v", err)
	}
	if _, ok := fs.(*gdriveFilesystem); !ok {
		t.Fatalf("filesystemFor(gdrive) returned %T", fs)
	}
	if _, err := filesystemFor(VolumeConfig{Name: "ftp", Type: "ftp"}); err == nil {
		t.Fatal("unsupported volume type should still be rejected")
	}
}

func TestGDriveAuthFailureDoesNotLeakSecrets(t *testing.T) {
	srv, fake := newFakeGDriveServer(t, "client-id", "super-secret-client", "super-secret-refresh")
	fake.denyToken = true
	fake.echoSecrets = true
	withGDriveEndpoints(t, srv)
	fs, err := filesystemFor(gdriveTestVolume(nil))
	if err != nil {
		t.Fatalf("filesystemFor: %v", err)
	}
	_, err = fs.Exists(context.Background(), "file.txt")
	if err == nil {
		t.Fatal("expected authentication failure")
	}
	msg := err.Error()
	if !strings.Contains(msg, "authentication failed") || !strings.Contains(msg, "invalid_grant") {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, leaked := range []string{"super-secret-client", "super-secret-refresh"} {
		if strings.Contains(msg, leaked) {
			t.Fatalf("error leaked %q: %s", leaked, msg)
		}
	}
}

func TestGDriveRoundTripExistsDeleteAndProbe(t *testing.T) {
	srv, fake := newFakeGDriveServer(t, "client-id", "super-secret-client", "super-secret-refresh")
	withGDriveEndpoints(t, srv)
	fs, err := filesystemFor(gdriveTestVolume(map[string]any{"folder_id": "folder-123"}))
	if err != nil {
		t.Fatalf("filesystemFor: %v", err)
	}
	ctx := context.Background()
	src := filepath.Join(t.TempDir(), "source.txt")
	if err := os.WriteFile(src, []byte("hello gdrive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "nested/file.txt"); err != nil {
		t.Fatalf("PutFile: %v", err)
	}
	files, tokenRequests := fake.snapshot()
	if len(files) != 1 {
		t.Fatalf("expected 1 file, got %d", len(files))
	}
	for _, file := range files {
		if file.name != "nested/file.txt" || file.parent != "folder-123" || string(file.content) != "hello gdrive" {
			t.Fatalf("unexpected stored file: %+v", file)
		}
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
	if err != nil || string(data) != "hello gdrive" {
		t.Fatalf("downloaded content = %q err=%v", data, err)
	}
	reader, err := fs.OpenReader(ctx, "nested/file.txt")
	if err != nil {
		t.Fatalf("OpenReader: %v", err)
	}
	streamed, err := io.ReadAll(reader)
	_ = reader.Close()
	if err != nil || string(streamed) != "hello gdrive" {
		t.Fatalf("streamed content = %q err=%v", streamed, err)
	}

	// Uploading the same name updates the existing file instead of duplicating.
	if err := os.WriteFile(src, []byte("updated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fs.PutFile(ctx, src, "nested/file.txt"); err != nil {
		t.Fatalf("PutFile update: %v", err)
	}
	files, _ = fake.snapshot()
	if len(files) != 1 {
		t.Fatalf("update should keep one file, got %d", len(files))
	}
	for _, file := range files {
		if string(file.content) != "updated" {
			t.Fatalf("updated content = %q", file.content)
		}
	}

	// The access token is cached across requests.
	if tokenRequests != 1 {
		t.Fatalf("expected 1 token request, got %d", tokenRequests)
	}

	if _, err := fs.OpenReader(ctx, "../escape.txt"); err == nil {
		t.Fatal("OpenReader should reject path traversal")
	}
	if err := fs.DeleteFile(ctx, "missing.txt"); err != nil {
		t.Fatalf("DeleteFile missing: %v", err)
	}
	fake.deleteReturns404 = true
	if err := fs.DeleteFile(ctx, "nested/file.txt"); err != nil {
		t.Fatalf("DeleteFile should ignore 404: %v", err)
	}
	fake.deleteReturns404 = false
	if err := fs.DeleteFile(ctx, "nested/file.txt"); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}

	if err := fs.TestConnection(ctx); err != nil {
		t.Fatalf("TestConnection: %v", err)
	}
	files, _ = fake.snapshot()
	if len(files) != 0 {
		t.Fatalf("probe files left behind: %v", files)
	}
}
