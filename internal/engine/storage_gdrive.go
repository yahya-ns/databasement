package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"databasement/internal/model"
)

// Google Drive endpoints. They are variables so tests can point the client at a
// fake server without touching the production defaults.
var (
	GDriveTokenURL      = "https://oauth2.googleapis.com/token"
	GDriveAPIBaseURL    = "https://www.googleapis.com/drive/v3"
	GDriveUploadBaseURL = "https://www.googleapis.com/upload/drive/v3"
)

var gdriveHTTPClient = &http.Client{Transport: http.DefaultTransport}

// gdriveFilesystem stores archives in a Google Drive folder using the Drive v3
// REST API and an OAuth2 refresh token.
type gdriveFilesystem struct {
	name         string
	clientID     string
	clientSecret string
	refreshToken string
	folderID     string
	client       *http.Client
	now          func() time.Time
	tokenURL     string
	apiBase      string
	uploadBase   string

	mu          sync.Mutex
	cachedToken string
	tokenExpiry time.Time
}

func newGDriveFilesystem(vol VolumeConfig) (*gdriveFilesystem, error) {
	clientID := strings.TrimSpace(vol.String("client_id"))
	clientSecret := strings.TrimSpace(vol.String("client_secret"))
	refreshToken := strings.TrimSpace(vol.String("refresh_token"))
	folderID := strings.TrimSpace(vol.String("folder_id"))
	if clientID == "" {
		return nil, fmt.Errorf("volume %q: client_id is required", vol.Name)
	}
	if clientSecret == "" {
		return nil, fmt.Errorf("volume %q: client_secret is required", vol.Name)
	}
	if refreshToken == "" {
		return nil, fmt.Errorf("volume %q: refresh_token is required", vol.Name)
	}
	if len(folderID) > 255 {
		return nil, fmt.Errorf("volume %q: folder_id may not exceed 255 characters", vol.Name)
	}
	for _, r := range folderID {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return nil, fmt.Errorf("volume %q: folder_id contains invalid characters", vol.Name)
		}
	}
	return &gdriveFilesystem{
		name:         vol.Name,
		clientID:     clientID,
		clientSecret: clientSecret,
		refreshToken: refreshToken,
		folderID:     folderID,
		client:       gdriveHTTPClient,
		now:          time.Now,
		tokenURL:     GDriveTokenURL,
		apiBase:      strings.TrimRight(GDriveAPIBaseURL, "/"),
		uploadBase:   strings.TrimRight(GDriveUploadBaseURL, "/"),
	}, nil
}

// redact removes configured secrets from an error detail before it is shown.
func (g *gdriveFilesystem) redact(text string) string {
	for _, secret := range []string{g.clientSecret, g.refreshToken} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text
}

// accessToken returns a cached OAuth access token, refreshing it via the
// refresh-token flow when missing or close to expiry.
func (g *gdriveFilesystem) accessToken(ctx context.Context) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	if g.cachedToken != "" && now.Before(g.tokenExpiry) {
		return g.cachedToken, nil
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {g.clientID},
		"client_secret": {g.clientSecret},
		"refresh_token": {g.refreshToken},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := g.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("Google Drive authentication request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return "", fmt.Errorf("Google Drive authentication response could not be read: %w", err)
	}
	var parsed struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
		Error       string `json:"error"`
		ErrorDesc   string `json:"error_description"`
		TokenType   string `json:"token_type"`
		Scope       string `json:"scope"`
	}
	_ = json.Unmarshal(data, &parsed)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 || parsed.AccessToken == "" {
		detail := strings.TrimSpace(parsed.Error)
		if parsed.ErrorDesc != "" {
			if detail != "" {
				detail += ": "
			}
			detail += parsed.ErrorDesc
		}
		if detail == "" {
			detail = strings.TrimSpace(string(data))
		}
		if detail == "" {
			detail = resp.Status
		}
		detail = g.redact(detail)
		return "", fmt.Errorf("Google Drive authentication failed (%s)", detail)
	}
	expiresIn := parsed.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	margin := int64(60)
	if expiresIn <= 120 {
		margin = expiresIn / 2
	}
	g.cachedToken = parsed.AccessToken
	g.tokenExpiry = now.Add(time.Duration(expiresIn-margin) * time.Second)
	return g.cachedToken, nil
}

// doDrive performs an authenticated Drive API request. The caller owns the
// response body and must close it.
func (g *gdriveFilesystem) doDrive(ctx context.Context, method, rawURL string, body io.Reader, contentType string) (*http.Response, error) {
	token, err := g.accessToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Google Drive request failed: %w", err)
	}
	return resp, nil
}

// driveError builds a readable error from a non-2xx Drive response and closes
// its body, redacting configured secrets.
func (g *gdriveFilesystem) driveError(resp *http.Response, action string) error {
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var parsed struct {
		Error struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
			Status  string `json:"status"`
		} `json:"error"`
	}
	_ = json.Unmarshal(data, &parsed)
	detail := strings.TrimSpace(parsed.Error.Message)
	if detail == "" {
		detail = strings.TrimSpace(string(data))
	}
	if len(detail) > 512 {
		detail = detail[:512]
	}
	if detail == "" {
		detail = resp.Status
	}
	return fmt.Errorf("Google Drive %s failed (HTTP %d): %s", action, resp.StatusCode, g.redact(detail))
}

func escapeDriveQuery(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `'`, `\'`)
	return value
}

// findFile returns the id of the file with the given name (inside folderID
// when configured), or an empty string when it does not exist.
func (g *gdriveFilesystem) findFile(ctx context.Context, name string) (string, error) {
	query := fmt.Sprintf("name = '%s' and trashed = false", escapeDriveQuery(name))
	if g.folderID != "" {
		query += fmt.Sprintf(" and '%s' in parents", escapeDriveQuery(g.folderID))
	}
	params := url.Values{
		"q":                         {query},
		"fields":                    {"files(id,name)"},
		"pageSize":                  {"1"},
		"supportsAllDrives":         {"true"},
		"includeItemsFromAllDrives": {"true"},
	}
	resp, err := g.doDrive(ctx, http.MethodGet, g.apiBase+"/files?"+params.Encode(), nil, "")
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", g.driveError(resp, "list files")
	}
	defer resp.Body.Close()
	var out struct {
		Files []struct {
			ID string `json:"id"`
		} `json:"files"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return "", fmt.Errorf("Google Drive list response could not be decoded: %w", err)
	}
	if len(out.Files) == 0 {
		return "", nil
	}
	return out.Files[0].ID, nil
}

func (g *gdriveFilesystem) remoteName(remoteName string) (string, error) {
	clean, err := normalizeRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	return clean, nil
}

// uploadFile creates a new Drive file or replaces the content of an existing
// one via a multipart/related upload.
func (g *gdriveFilesystem) uploadFile(ctx context.Context, existingID, name, localPath string) error {
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat local file: %w", err)
	}
	metadata := map[string]any{"name": name}
	if existingID == "" && g.folderID != "" {
		metadata["parents"] = []string{g.folderID}
	}
	metaJSON, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	boundary := "databasement-" + model.NewID()
	prefix := fmt.Sprintf("--%s\r\nContent-Type: application/json; charset=UTF-8\r\n\r\n%s\r\n--%s\r\nContent-Type: application/octet-stream\r\n\r\n", boundary, metaJSON, boundary)
	suffix := fmt.Sprintf("\r\n--%s--\r\n", boundary)
	body := io.MultiReader(strings.NewReader(prefix), f, strings.NewReader(suffix))
	contentLength := int64(len(prefix)) + info.Size() + int64(len(suffix))

	method := http.MethodPost
	target := g.uploadBase + "/files?uploadType=multipart&supportsAllDrives=true&fields=id"
	if existingID != "" {
		method = http.MethodPatch
		target = g.uploadBase + "/files/" + url.PathEscape(existingID) + "?uploadType=multipart&supportsAllDrives=true&fields=id"
	}
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return err
	}
	req.ContentLength = contentLength
	req.Header.Set("Content-Type", "multipart/related; boundary="+boundary)
	token, err := g.accessToken(ctx)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := g.client.Do(req)
	if err != nil {
		return fmt.Errorf("upload to Google Drive: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return g.driveError(resp, "upload")
	}
	drainAndClose(resp.Body)
	return nil
}

// PutFile uploads localPath to Google Drive under remoteName.
func (g *gdriveFilesystem) PutFile(ctx context.Context, localPath, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := g.remoteName(remoteName)
	if err != nil {
		return err
	}
	existingID, err := g.findFile(ctx, name)
	if err != nil {
		return err
	}
	return g.uploadFile(ctx, existingID, name, localPath)
}

// GetFile downloads remoteName from Google Drive into localPath.
func (g *gdriveFilesystem) GetFile(ctx context.Context, remoteName, localPath string) error {
	reader, err := g.OpenReader(ctx, remoteName)
	if err != nil {
		return err
	}
	defer reader.Close()
	out, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("create local file: %w", err)
	}
	if _, err := io.Copy(out, reader); err != nil {
		_ = out.Close()
		_ = os.Remove(localPath)
		return fmt.Errorf("copy stored file: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(localPath)
		return err
	}
	return nil
}

// OpenReader streams a stored Google Drive file.
func (g *gdriveFilesystem) OpenReader(ctx context.Context, remoteName string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	name, err := g.remoteName(remoteName)
	if err != nil {
		return nil, err
	}
	id, err := g.findFile(ctx, name)
	if err != nil {
		return nil, err
	}
	if id == "" {
		return nil, fmt.Errorf("Google Drive file %q not found", name)
	}
	params := url.Values{"alt": {"media"}, "supportsAllDrives": {"true"}}
	resp, err := g.doDrive(ctx, http.MethodGet, g.apiBase+"/files/"+url.PathEscape(id)+"?"+params.Encode(), nil, "")
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, g.driveError(resp, "download")
	}
	return resp.Body, nil
}

// DeleteFile removes remoteName from Google Drive. Missing files are ignored.
func (g *gdriveFilesystem) DeleteFile(ctx context.Context, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	name, err := g.remoteName(remoteName)
	if err != nil {
		return err
	}
	id, err := g.findFile(ctx, name)
	if err != nil {
		return err
	}
	if id == "" {
		return nil
	}
	resp, err := g.doDrive(ctx, http.MethodDelete, g.apiBase+"/files/"+url.PathEscape(id)+"?supportsAllDrives=true", nil, "")
	if err != nil {
		return err
	}
	if resp.StatusCode == http.StatusNotFound {
		drainAndClose(resp.Body)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return g.driveError(resp, "delete")
	}
	drainAndClose(resp.Body)
	return nil
}

// Exists reports whether remoteName is present in Google Drive.
func (g *gdriveFilesystem) Exists(ctx context.Context, remoteName string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	name, err := g.remoteName(remoteName)
	if err != nil {
		return false, err
	}
	id, err := g.findFile(ctx, name)
	if err != nil {
		return false, err
	}
	return id != "", nil
}

// TestConnection writes a probe file, reads it back and deletes it.
func (g *gdriveFilesystem) TestConnection(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	probe, err := os.CreateTemp("", "databasement-probe-*")
	if err != nil {
		return fmt.Errorf("create probe file: %w", err)
	}
	probePath := probe.Name()
	defer os.Remove(probePath)
	if _, err := probe.WriteString("ok"); err != nil {
		_ = probe.Close()
		return fmt.Errorf("write probe: %w", err)
	}
	if err := probe.Close(); err != nil {
		return err
	}
	remoteName := ".databasement-probe-" + model.NewID()
	if err := g.PutFile(ctx, probePath, remoteName); err != nil {
		return fmt.Errorf("Google Drive folder is not writable: %w", err)
	}
	deleted := false
	defer func() {
		if !deleted {
			_ = g.DeleteFile(context.Background(), remoteName)
		}
	}()
	reader, err := g.OpenReader(ctx, remoteName)
	if err != nil {
		return fmt.Errorf("read probe: %w", err)
	}
	content, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil {
		return fmt.Errorf("read probe: %w", readErr)
	}
	if closeErr != nil {
		return fmt.Errorf("read probe: %w", closeErr)
	}
	if string(content) != "ok" {
		return fmt.Errorf("read probe: unexpected content %q", string(content))
	}
	deleted = true
	if err := g.DeleteFile(ctx, remoteName); err != nil {
		return fmt.Errorf("delete probe: %w", err)
	}
	return nil
}
