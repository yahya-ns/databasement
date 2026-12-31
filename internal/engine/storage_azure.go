package engine

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"databasement/internal/model"
)

const (
	azureDefaultEndpointSuffix = "core.windows.net"
	azureAPIVersion            = "2021-12-02"
)

// azureConnectionInfo holds the values parsed from an Azure storage connection
// string.
type azureConnectionInfo struct {
	AccountName    string
	AccountKey     string
	Endpoint       string
	EndpointSuffix string
}

// ParseAzureConnectionString parses an Azure storage connection string into
// the account name, account key and optional endpoints. It accepts the
// semicolon-separated key=value form used by the Azure SDKs.
func ParseAzureConnectionString(raw string) (azureConnectionInfo, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return azureConnectionInfo{}, fmt.Errorf("connection string is empty")
	}
	var info azureConnectionInfo
	for _, part := range strings.Split(raw, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			return azureConnectionInfo{}, fmt.Errorf("connection string entry %q is not a key=value pair", key)
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		switch key {
		case "accountname":
			info.AccountName = value
		case "accountkey":
			info.AccountKey = value
		case "blobendpoint":
			info.Endpoint = strings.TrimRight(value, "/")
		case "endpointsuffix":
			info.EndpointSuffix = value
		case "defaultendpointsprotocol", "endpoint":
			// Accepted for compatibility; the protocol is part of the URL.
		case "sharedaccesssignature":
			return azureConnectionInfo{}, fmt.Errorf("connection string SAS tokens are not supported; use an account key")
		default:
			return azureConnectionInfo{}, fmt.Errorf("connection string contains an unsupported key %q", key)
		}
	}
	if info.AccountName == "" {
		return azureConnectionInfo{}, fmt.Errorf("connection string is missing AccountName")
	}
	if info.AccountKey == "" {
		return azureConnectionInfo{}, fmt.Errorf("connection string is missing AccountKey")
	}
	return info, nil
}

type azureOptions struct {
	accountName    string
	accountKey     string
	container      string
	prefix         string
	endpoint       string
	endpointSuffix string
}

// azureFilesystem stores archives in an Azure Blob Storage container using the
// Blob REST API with Shared Key authentication.
type azureFilesystem struct {
	name   string
	opts   azureOptions
	key    []byte
	client *http.Client
	now    func() time.Time
}

func azureOptionsFromVolume(vol VolumeConfig) (azureOptions, []byte, error) {
	opts := azureOptions{
		accountName:    strings.TrimSpace(vol.String("account_name")),
		accountKey:     strings.TrimSpace(vol.String("account_key")),
		container:      strings.TrimSpace(vol.String("container")),
		prefix:         strings.TrimSpace(vol.String("prefix")),
		endpoint:       strings.TrimSpace(vol.String("endpoint")),
		endpointSuffix: strings.TrimSpace(vol.String("endpoint_suffix")),
	}
	connectionString := strings.TrimSpace(vol.String("connection_string"))
	if connectionString != "" && (opts.accountName == "" || opts.accountKey == "") {
		info, err := ParseAzureConnectionString(connectionString)
		if err != nil {
			return azureOptions{}, nil, fmt.Errorf("volume %q: %w", vol.Name, err)
		}
		if opts.accountName == "" {
			opts.accountName = info.AccountName
		}
		if opts.accountKey == "" {
			opts.accountKey = info.AccountKey
		}
		if opts.endpoint == "" {
			opts.endpoint = info.Endpoint
		}
		if opts.endpointSuffix == "" {
			opts.endpointSuffix = info.EndpointSuffix
		}
	}
	if opts.accountName == "" {
		return azureOptions{}, nil, fmt.Errorf("volume %q: account_name is required", vol.Name)
	}
	if strings.ContainsAny(opts.accountName, "/\\?#\x00 \t\r\n") {
		return azureOptions{}, nil, fmt.Errorf("volume %q: account_name contains invalid characters", vol.Name)
	}
	if opts.accountKey == "" {
		return azureOptions{}, nil, fmt.Errorf("volume %q: account_key is required", vol.Name)
	}
	key, err := base64.StdEncoding.DecodeString(opts.accountKey)
	if err != nil || len(key) == 0 {
		return azureOptions{}, nil, fmt.Errorf("volume %q: account_key must be a base64-encoded storage account key", vol.Name)
	}
	if opts.container == "" {
		return azureOptions{}, nil, fmt.Errorf("volume %q: container is required", vol.Name)
	}
	if strings.ContainsAny(opts.container, "/\\?#\x00 \t\r\n") {
		return azureOptions{}, nil, fmt.Errorf("volume %q: container contains invalid characters", vol.Name)
	}
	if err := validateS3Prefix(opts.prefix); err != nil {
		return azureOptions{}, nil, fmt.Errorf("volume %q: %w", vol.Name, err)
	}
	opts.prefix = strings.Trim(opts.prefix, "/")
	if opts.endpoint != "" {
		u, err := parseS3Endpoint(opts.endpoint)
		if err != nil {
			return azureOptions{}, nil, fmt.Errorf("volume %q: invalid endpoint: %w", vol.Name, err)
		}
		opts.endpoint = strings.TrimRight(u.String(), "/")
	}
	if opts.endpointSuffix == "" {
		opts.endpointSuffix = azureDefaultEndpointSuffix
	}
	if strings.ContainsAny(opts.endpointSuffix, "/\\?#\x00 \t\r\n") {
		return azureOptions{}, nil, fmt.Errorf("volume %q: endpoint_suffix contains invalid characters", vol.Name)
	}
	if len(opts.endpointSuffix) > 255 {
		return azureOptions{}, nil, fmt.Errorf("volume %q: endpoint_suffix may not exceed 255 characters", vol.Name)
	}
	return opts, key, nil
}

func newAzureFilesystem(vol VolumeConfig) (*azureFilesystem, error) {
	opts, key, err := azureOptionsFromVolume(vol)
	if err != nil {
		return nil, err
	}
	return &azureFilesystem{
		name:   vol.Name,
		opts:   opts,
		key:    key,
		client: s3HTTPClient,
		now:    time.Now,
	}, nil
}

// redact removes the configured account key from an error detail before it is
// shown.
func (a *azureFilesystem) redact(text string) string {
	if a.opts.accountKey != "" {
		text = strings.ReplaceAll(text, a.opts.accountKey, "[redacted]")
	}
	return text
}

// blobPath returns the container-relative blob name including the prefix.
func (a *azureFilesystem) blobPath(remoteName string) (string, error) {
	clean, err := normalizeRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	if a.opts.prefix == "" {
		return clean, nil
	}
	return a.opts.prefix + "/" + clean, nil
}

func (a *azureFilesystem) blobURL(blob string) (*url.URL, error) {
	if blob == "" {
		return nil, fmt.Errorf("invalid storage file name")
	}
	scheme := "https"
	host := a.opts.accountName + ".blob." + a.opts.endpointSuffix
	basePath := ""
	if a.opts.endpoint != "" {
		u, err := parseS3Endpoint(a.opts.endpoint)
		if err != nil {
			return nil, err
		}
		scheme = u.Scheme
		host = u.Host
		basePath = strings.TrimRight(u.Path, "/")
		if basePath == "/" {
			basePath = ""
		}
	}
	segments := []string{a.opts.container}
	segments = append(segments, strings.Split(blob, "/")...)
	decodedPath := basePath + "/" + strings.Join(segments, "/")
	encodedPath := escapedAzurePath(basePath) + "/" + escapedAzurePath(strings.Join(segments, "/"))
	return &url.URL{
		Scheme:   scheme,
		Host:     host,
		Path:     decodedPath,
		RawPath:  encodedPath,
		RawQuery: "",
	}, nil
}

// escapedAzurePath percent-encodes a slash-separated path while preserving
// the separators.
func escapedAzurePath(value string) string {
	if value == "" {
		return ""
	}
	parts := strings.Split(value, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

// signAzureRequest adds an Azure Storage Shared Key Authorization header to
// req. All x-ms-* headers must already be set on the request.
func (a *azureFilesystem) signAzureRequest(req *http.Request, contentLength int64) error {
	now := a.now().UTC().Format(http.TimeFormat)
	req.Header.Set("x-ms-date", now)
	req.Header.Set("x-ms-version", azureAPIVersion)

	headerNames := make([]string, 0)
	values := map[string]string{}
	for name, vals := range req.Header {
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "x-ms-") {
			headerNames = append(headerNames, lower)
			values[lower] = strings.Join(strings.Fields(strings.Join(vals, ",")), " ")
		}
	}
	sort.Strings(headerNames)
	var canonicalHeaders strings.Builder
	for _, name := range headerNames {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(values[name])
		canonicalHeaders.WriteByte('\n')
	}

	canonicalResource := "/" + a.opts.accountName + req.URL.Path
	query := req.URL.Query()
	if len(query) > 0 {
		lowered := make(map[string][]string, len(query))
		for key, vals := range query {
			lowered[strings.ToLower(key)] = vals
		}
		keys := make([]string, 0, len(lowered))
		for key := range lowered {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			vals := lowered[key]
			decoded := make([]string, len(vals))
			for i, v := range vals {
				if unescaped, err := url.QueryUnescape(v); err == nil {
					v = unescaped
				}
				decoded[i] = v
			}
			canonicalResource += "\n" + key + ":" + strings.Join(decoded, ",")
		}
	}

	contentLengthValue := ""
	if contentLength > 0 {
		contentLengthValue = strconv.FormatInt(contentLength, 10)
	}
	contentType := req.Header.Get("Content-Type")
	stringToSign := strings.Join([]string{
		req.Method,
		req.Header.Get("Content-Encoding"),
		req.Header.Get("Content-Language"),
		contentLengthValue,
		req.Header.Get("Content-MD5"),
		contentType,
		req.Header.Get("Date"),
		req.Header.Get("If-Modified-Since"),
		req.Header.Get("If-Match"),
		req.Header.Get("If-None-Match"),
		req.Header.Get("If-Unmodified-Since"),
		req.Header.Get("Range"),
	}, "\n") + "\n" + canonicalHeaders.String() + canonicalResource

	mac := hmac.New(sha256.New, a.key)
	_, _ = mac.Write([]byte(stringToSign))
	signature := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	req.Header.Set("Authorization", "SharedKey "+a.opts.accountName+":"+signature)
	return nil
}

func (a *azureFilesystem) request(ctx context.Context, method, blob string, body io.Reader, contentLength int64) (*http.Response, error) {
	u, err := a.blobURL(blob)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), body)
	if err != nil {
		return nil, err
	}
	req.ContentLength = contentLength
	if method == http.MethodPut {
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("x-ms-blob-type", "BlockBlob")
	}
	if err := a.signAzureRequest(req, contentLength); err != nil {
		return nil, err
	}
	return a.client.Do(req)
}

func (a *azureFilesystem) responseError(resp *http.Response, method, blob string) error {
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	var apiErr struct {
		Code    string `xml:"Code"`
		Message string `xml:"Message"`
	}
	_ = xml.Unmarshal(data, &apiErr)
	detail := strings.TrimSpace(apiErr.Code)
	if apiErr.Message != "" {
		if detail != "" {
			detail += ": "
		}
		detail += strings.TrimSpace(apiErr.Message)
	}
	if detail == "" {
		detail = strings.TrimSpace(string(data))
	}
	if detail == "" {
		detail = resp.Status
	}
	if len(detail) > 512 {
		detail = detail[:512]
	}
	return fmt.Errorf("Azure Blob %s %s failed (HTTP %d): %s", method, blob, resp.StatusCode, a.redact(detail))
}

// PutFile uploads localPath as a block blob under remoteName.
func (a *azureFilesystem) PutFile(ctx context.Context, localPath, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	blob, err := a.blobPath(remoteName)
	if err != nil {
		return err
	}
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return fmt.Errorf("stat local file: %w", err)
	}
	resp, err := a.request(ctx, http.MethodPut, blob, f, info.Size())
	if err != nil {
		return fmt.Errorf("upload to Azure Blob: %w", err)
	}
	if resp.StatusCode != http.StatusCreated {
		return a.responseError(resp, http.MethodPut, blob)
	}
	drainAndClose(resp.Body)
	return nil
}

// GetFile downloads remoteName from the container into localPath.
func (a *azureFilesystem) GetFile(ctx context.Context, remoteName, localPath string) error {
	reader, err := a.OpenReader(ctx, remoteName)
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

// OpenReader streams a stored blob.
func (a *azureFilesystem) OpenReader(ctx context.Context, remoteName string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	blob, err := a.blobPath(remoteName)
	if err != nil {
		return nil, err
	}
	resp, err := a.request(ctx, http.MethodGet, blob, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("download from Azure Blob: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, a.responseError(resp, http.MethodGet, blob)
	}
	return resp.Body, nil
}

// DeleteFile removes remoteName from the container. Missing blobs are ignored.
func (a *azureFilesystem) DeleteFile(ctx context.Context, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	blob, err := a.blobPath(remoteName)
	if err != nil {
		return err
	}
	resp, err := a.request(ctx, http.MethodDelete, blob, nil, 0)
	if err != nil {
		return fmt.Errorf("delete from Azure Blob: %w", err)
	}
	switch resp.StatusCode {
	case http.StatusAccepted, http.StatusNoContent:
		drainAndClose(resp.Body)
		return nil
	case http.StatusNotFound:
		drainAndClose(resp.Body)
		return nil
	default:
		return a.responseError(resp, http.MethodDelete, blob)
	}
}

// Exists reports whether remoteName is present in the container.
func (a *azureFilesystem) Exists(ctx context.Context, remoteName string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	blob, err := a.blobPath(remoteName)
	if err != nil {
		return false, err
	}
	resp, err := a.request(ctx, http.MethodHead, blob, nil, 0)
	if err != nil {
		return false, fmt.Errorf("check Azure Blob: %w", err)
	}
	defer drainAndClose(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("Azure Blob HEAD %s failed (HTTP %d)", blob, resp.StatusCode)
	}
}

// TestConnection writes a probe blob, reads it back and deletes it.
func (a *azureFilesystem) TestConnection(ctx context.Context) error {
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
	if err := a.PutFile(ctx, probePath, remoteName); err != nil {
		return fmt.Errorf("Azure Blob container is not writable: %w", err)
	}
	deleted := false
	defer func() {
		if !deleted {
			_ = a.DeleteFile(context.Background(), remoteName)
		}
	}()
	reader, err := a.OpenReader(ctx, remoteName)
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
	if err := a.DeleteFile(ctx, remoteName); err != nil {
		return fmt.Errorf("delete probe: %w", err)
	}
	return nil
}
