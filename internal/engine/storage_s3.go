package engine

import (
	"bufio"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"databasement/internal/model"
)

const (
	emptyPayloadSHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
	defaultRoleSession = "databasement"
)

var (
	errNoAWSCredentials = errors.New("no AWS credentials available")

	// s3HTTPClient is shared by every S3/STS request. Redirects are returned to
	// the caller instead of followed, because a redirected request would carry
	// a signature for the original URL.
	s3HTTPClient = &http.Client{
		Transport: http.DefaultTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

type awsCredentials struct {
	AccessKeyID     string
	SecretAccessKey string
	SessionToken    string
}

type s3Options struct {
	bucket          string
	prefix          string
	region          string
	customEndpoint  string
	publicEndpoint  string
	accessKeyID     string
	secretAccessKey string
	pathStyle       bool
	roleARN         string
	roleSessionName string
	stsEndpoint     string
}

// s3Filesystem stores archives in an S3-compatible object store using
// AWS Signature Version 4.
type s3Filesystem struct {
	name   string
	opts   s3Options
	creds  awsCredentials
	client *http.Client
	now    func() time.Time
}

func s3OptionsFromVolume(vol VolumeConfig) (s3Options, error) {
	opts := s3Options{
		bucket:          strings.TrimSpace(vol.String("bucket")),
		prefix:          strings.TrimSpace(vol.String("prefix")),
		region:          strings.TrimSpace(vol.String("region")),
		customEndpoint:  strings.TrimSpace(vol.String("custom_endpoint")),
		publicEndpoint:  strings.TrimSpace(vol.String("public_endpoint")),
		accessKeyID:     strings.TrimSpace(vol.String("access_key_id")),
		secretAccessKey: vol.String("secret_access_key"),
		roleARN:         strings.TrimSpace(vol.String("custom_role_arn")),
		roleSessionName: strings.TrimSpace(vol.String("role_session_name")),
		stsEndpoint:     strings.TrimSpace(vol.String("sts_endpoint")),
	}
	if opts.bucket == "" {
		return s3Options{}, fmt.Errorf("volume %q is missing an S3 bucket", vol.Name)
	}
	if strings.Contains(opts.bucket, "/") {
		return s3Options{}, fmt.Errorf("volume %q: bucket contains invalid character '/'", vol.Name)
	}
	if opts.region == "" {
		opts.region = "us-east-1"
	}
	if opts.roleSessionName == "" {
		opts.roleSessionName = defaultRoleSession
	}
	if err := validateS3Prefix(opts.prefix); err != nil {
		return s3Options{}, fmt.Errorf("volume %q: %w", vol.Name, err)
	}
	if opts.customEndpoint != "" {
		if _, err := parseS3Endpoint(opts.customEndpoint); err != nil {
			return s3Options{}, fmt.Errorf("volume %q: invalid custom_endpoint: %w", vol.Name, err)
		}
	}
	if opts.stsEndpoint != "" {
		if _, err := parseS3Endpoint(opts.stsEndpoint); err != nil {
			return s3Options{}, fmt.Errorf("volume %q: invalid sts_endpoint: %w", vol.Name, err)
		}
	}
	if raw, ok := vol.Config["use_path_style_endpoint"]; ok {
		pathStyle, ok := valueAsBool(raw)
		if !ok {
			return s3Options{}, fmt.Errorf("volume %q: invalid use_path_style_endpoint value", vol.Name)
		}
		opts.pathStyle = pathStyle
	}
	return opts, nil
}

func validateS3Prefix(prefix string) error {
	if len(prefix) > 255 {
		return fmt.Errorf("prefix may not be greater than 255 characters")
	}
	if prefix == "" {
		return nil
	}
	if strings.ContainsRune(prefix, '\x00') {
		return fmt.Errorf("prefix must not contain null bytes")
	}
	if strings.Contains(prefix, "..") {
		return fmt.Errorf("prefix must not contain path traversal sequences (..)")
	}
	if strings.Contains(prefix, `\`) {
		return fmt.Errorf("prefix must not contain backslashes")
	}
	if strings.HasPrefix(prefix, "/") {
		return fmt.Errorf("prefix must be a relative path")
	}
	return nil
}

func parseS3Endpoint(raw string) (*url.URL, error) {
	if len(raw) > 255 {
		return nil, fmt.Errorf("URL may not be greater than 255 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || strings.Contains(u.Host, "%") {
		return nil, fmt.Errorf("must be a valid URL including a scheme and host")
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
	default:
		return nil, fmt.Errorf("must use the http or https scheme")
	}
	return u, nil
}

func valueAsBool(raw any) (bool, bool) {
	switch v := raw.(type) {
	case bool:
		return v, true
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		return parsed, err == nil
	case float64:
		return v != 0, true
	case int:
		return v != 0, true
	case nil:
		return false, true
	default:
		return false, false
	}
}

func newS3Filesystem(vol VolumeConfig) (*s3Filesystem, error) {
	opts, err := s3OptionsFromVolume(vol)
	if err != nil {
		return nil, err
	}
	creds, err := resolveAWSCredentials(opts.accessKeyID, opts.secretAccessKey)
	if err != nil {
		return nil, fmt.Errorf("volume %q: %w", vol.Name, err)
	}
	fs := &s3Filesystem{
		name:   vol.Name,
		opts:   opts,
		creds:  creds,
		client: s3HTTPClient,
		now:    time.Now,
	}
	if opts.roleARN != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		assumed, err := fs.assumeRole(ctx, creds)
		if err != nil {
			return nil, fmt.Errorf("volume %q: %w", vol.Name, err)
		}
		fs.creds = assumed
	}
	return fs, nil
}

func resolveAWSCredentials(accessKeyID, secretAccessKey string) (awsCredentials, error) {
	if accessKeyID != "" || secretAccessKey != "" {
		if accessKeyID == "" || secretAccessKey == "" {
			return awsCredentials{}, fmt.Errorf("access_key_id and secret_access_key must be provided together")
		}
		return awsCredentials{AccessKeyID: accessKeyID, SecretAccessKey: secretAccessKey}, nil
	}
	envAccess := strings.TrimSpace(os.Getenv("AWS_ACCESS_KEY_ID"))
	envSecret := strings.TrimSpace(os.Getenv("AWS_SECRET_ACCESS_KEY"))
	if envAccess != "" || envSecret != "" {
		if envAccess == "" || envSecret == "" {
			return awsCredentials{}, fmt.Errorf("AWS_ACCESS_KEY_ID and AWS_SECRET_ACCESS_KEY must both be set")
		}
		return awsCredentials{
			AccessKeyID:     envAccess,
			SecretAccessKey: envSecret,
			SessionToken:    strings.TrimSpace(os.Getenv("AWS_SESSION_TOKEN")),
		}, nil
	}
	creds, err := loadSharedCredentials()
	if err == nil {
		return creds, nil
	}
	if errors.Is(err, errNoAWSCredentials) {
		return awsCredentials{}, fmt.Errorf("no AWS credentials configured: set access_key_id and secret_access_key, or provide AWS_ACCESS_KEY_ID/AWS_SECRET_ACCESS_KEY or ~/.aws/credentials")
	}
	return awsCredentials{}, fmt.Errorf("load AWS credentials: %w", err)
}

func loadSharedCredentials() (awsCredentials, error) {
	path := strings.TrimSpace(os.Getenv("AWS_SHARED_CREDENTIALS_FILE"))
	if path == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return awsCredentials{}, fmt.Errorf("%w: %v", errNoAWSCredentials, err)
		}
		path = filepath.Join(home, ".aws", "credentials")
	}
	profile := strings.TrimSpace(os.Getenv("AWS_PROFILE"))
	if profile == "" {
		profile = strings.TrimSpace(os.Getenv("AWS_DEFAULT_PROFILE"))
	}
	if profile == "" {
		profile = "default"
	}
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return awsCredentials{}, errNoAWSCredentials
		}
		return awsCredentials{}, err
	}
	defer f.Close()

	values := map[string]string{}
	current := ""
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			current = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		if current != profile {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	if err := scanner.Err(); err != nil {
		return awsCredentials{}, err
	}
	creds := awsCredentials{
		AccessKeyID:     values["aws_access_key_id"],
		SecretAccessKey: values["aws_secret_access_key"],
		SessionToken:    values["aws_session_token"],
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" {
		return awsCredentials{}, fmt.Errorf("%w: profile %q not found in %s", errNoAWSCredentials, profile, path)
	}
	return creds, nil
}

type stsCachedCredentials struct {
	creds      awsCredentials
	expiration time.Time
}

var (
	stsCacheMu sync.Mutex
	stsCache   = map[string]stsCachedCredentials{}
)

// assumeRole exchanges the base credentials for temporary role credentials
// through the STS AssumeRole query API.
func (s *s3Filesystem) assumeRole(ctx context.Context, base awsCredentials) (awsCredentials, error) {
	endpoint := s.opts.stsEndpoint
	if endpoint == "" {
		endpoint = "https://sts." + s.opts.region + ".amazonaws.com"
	}
	cacheKey := stsCacheKey(endpoint, s.opts, base)
	now := s.now().UTC()
	stsCacheMu.Lock()
	if entry, ok := stsCache[cacheKey]; ok && now.Before(entry.expiration.Add(-5*time.Minute)) {
		stsCacheMu.Unlock()
		return entry.creds, nil
	}
	stsCacheMu.Unlock()

	u, err := parseS3Endpoint(endpoint)
	if err != nil {
		return awsCredentials{}, fmt.Errorf("invalid STS endpoint: %w", err)
	}
	form := url.Values{
		"Action":          {"AssumeRole"},
		"Version":         {"2011-06-15"},
		"RoleArn":         {s.opts.roleARN},
		"RoleSessionName": {s.opts.roleSessionName},
	}
	body := form.Encode()
	sum := sha256.Sum256([]byte(body))
	payloadHash := hex.EncodeToString(sum[:])

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(body))
	if err != nil {
		return awsCredentials{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if err := signAWSRequest(req, payloadHash, s.opts.region, "sts", base, now, map[string]string{
		"content-type": "application/x-www-form-urlencoded",
	}); err != nil {
		return awsCredentials{}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return awsCredentials{}, fmt.Errorf("STS AssumeRole request failed: %w", err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return awsCredentials{}, fmt.Errorf("read STS response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var apiErr struct {
			Code    string `xml:"Error>Code"`
			Message string `xml:"Error>Message"`
		}
		_ = xml.Unmarshal(data, &apiErr)
		detail := strings.TrimSpace(apiErr.Code)
		if apiErr.Message != "" {
			if detail != "" {
				detail += ": "
			}
			detail += apiErr.Message
		}
		if detail == "" {
			detail = strings.TrimSpace(string(data))
		}
		if detail == "" {
			detail = resp.Status
		}
		return awsCredentials{}, fmt.Errorf("STS AssumeRole failed (HTTP %d): %s", resp.StatusCode, detail)
	}
	var out struct {
		Result struct {
			Credentials struct {
				AccessKeyID     string `xml:"AccessKeyId"`
				SecretAccessKey string `xml:"SecretAccessKey"`
				SessionToken    string `xml:"SessionToken"`
				Expiration      string `xml:"Expiration"`
			} `xml:"Credentials"`
		} `xml:"AssumeRoleResult"`
	}
	if err := xml.Unmarshal(data, &out); err != nil {
		return awsCredentials{}, fmt.Errorf("decode STS response: %w", err)
	}
	creds := awsCredentials{
		AccessKeyID:     out.Result.Credentials.AccessKeyID,
		SecretAccessKey: out.Result.Credentials.SecretAccessKey,
		SessionToken:    out.Result.Credentials.SessionToken,
	}
	if creds.AccessKeyID == "" || creds.SecretAccessKey == "" || creds.SessionToken == "" {
		return awsCredentials{}, fmt.Errorf("STS AssumeRole returned incomplete credentials")
	}
	expiration, err := time.Parse(time.RFC3339, out.Result.Credentials.Expiration)
	if err != nil {
		expiration = now.Add(15 * time.Minute)
	}
	stsCacheMu.Lock()
	stsCache[cacheKey] = stsCachedCredentials{creds: creds, expiration: expiration}
	stsCacheMu.Unlock()
	return creds, nil
}

func stsCacheKey(endpoint string, opts s3Options, base awsCredentials) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		endpoint, opts.region, opts.roleARN, opts.roleSessionName,
		base.AccessKeyID, base.SecretAccessKey, base.SessionToken,
	}, "\x00")))
	return hex.EncodeToString(sum[:])
}

func awsEncode(value string, encodeSlash bool) string {
	const hexDigits = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(value); i++ {
		c := value[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '~' || (!encodeSlash && c == '/') {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hexDigits[c>>4])
		b.WriteByte(hexDigits[c&0x0f])
	}
	return b.String()
}

func awsEncodePath(path string) string {
	return awsEncode(path, false)
}

func canonicalQuery(query url.Values) string {
	if len(query) == 0 {
		return ""
	}
	type pair struct{ key, value string }
	pairs := make([]pair, 0, len(query))
	for key, values := range query {
		encodedKey := awsEncode(key, true)
		if len(values) == 0 {
			pairs = append(pairs, pair{key: encodedKey})
			continue
		}
		for _, value := range values {
			pairs = append(pairs, pair{key: encodedKey, value: awsEncode(value, true)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].key != pairs[j].key {
			return pairs[i].key < pairs[j].key
		}
		return pairs[i].value < pairs[j].value
	})
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, p.key+"="+p.value)
	}
	return strings.Join(parts, "&")
}

func hmacSHA256(key []byte, value string) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte(value))
	return mac.Sum(nil)
}

// signAWSRequest signs req with AWS Signature Version 4. extraHeaders lists
// additional headers to include in the signature (name => value); they are set
// on the request if not already present.
func signAWSRequest(req *http.Request, payloadHash, region, service string, creds awsCredentials, now time.Time, extraHeaders map[string]string) error {
	now = now.UTC()
	amzDate := now.Format("20060102T150405Z")
	shortDate := now.Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)
	if creds.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", creds.SessionToken)
	}
	for name, value := range extraHeaders {
		if req.Header.Get(name) == "" {
			req.Header.Set(name, value)
		}
	}

	host := req.URL.Host
	headers := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if creds.SessionToken != "" {
		headers["x-amz-security-token"] = creds.SessionToken
	}
	for name, value := range extraHeaders {
		lower := strings.ToLower(name)
		if actual := req.Header.Get(name); actual != "" {
			value = actual
		}
		headers[lower] = strings.TrimSpace(value)
	}
	names := make([]string, 0, len(headers))
	for name := range headers {
		names = append(names, name)
	}
	sort.Strings(names)
	var canonicalHeaders strings.Builder
	for _, name := range names {
		canonicalHeaders.WriteString(name)
		canonicalHeaders.WriteByte(':')
		canonicalHeaders.WriteString(headers[name])
		canonicalHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(names, ";")
	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery(req.URL.Query()),
		canonicalHeaders.String() + "\n",
		signedHeaders,
		payloadHash,
	}, "\n")
	canonicalSum := sha256.Sum256([]byte(canonicalRequest))
	scope := shortDate + "/" + region + "/" + service + "/aws4_request"
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		hex.EncodeToString(canonicalSum[:]),
	}, "\n")
	signingKey := hmacSHA256([]byte("AWS4"+creds.SecretAccessKey), shortDate)
	signingKey = hmacSHA256(signingKey, region)
	signingKey = hmacSHA256(signingKey, service)
	signingKey = hmacSHA256(signingKey, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+creds.AccessKeyID+"/"+scope+", SignedHeaders="+signedHeaders+", Signature="+signature)
	return nil
}

func (s *s3Filesystem) objectKey(remoteName string) (string, error) {
	clean, err := normalizeRemoteName(remoteName)
	if err != nil {
		return "", err
	}
	prefix := strings.Trim(s.opts.prefix, "/")
	if prefix == "" {
		return clean, nil
	}
	return prefix + "/" + clean, nil
}

func (s *s3Filesystem) objectURL(key string) (*url.URL, error) {
	scheme := "https"
	host := "s3." + s.opts.region + ".amazonaws.com"
	basePath := ""
	if s.opts.customEndpoint != "" {
		u, err := parseS3Endpoint(s.opts.customEndpoint)
		if err != nil {
			return nil, err
		}
		scheme = u.Scheme
		host = u.Host
		basePath = strings.TrimRight(u.Path, "/")
		if basePath == "/" {
			basePath = ""
		}
		if basePath != "" && !strings.HasPrefix(basePath, "/") {
			basePath = "/" + basePath
		}
	}
	if !s.opts.pathStyle {
		host = s.opts.bucket + "." + host
	}
	var decodedPath, encodedSuffix string
	if s.opts.pathStyle {
		decodedPath = basePath + "/" + s.opts.bucket + "/" + key
		encodedSuffix = "/" + awsEncode(s.opts.bucket, true) + "/" + awsEncodePath(key)
	} else {
		decodedPath = basePath + "/" + key
		encodedSuffix = "/" + awsEncodePath(key)
	}
	encodedPath := awsEncodePath(basePath) + encodedSuffix
	u := &url.URL{
		Scheme:   scheme,
		Host:     host,
		Path:     decodedPath,
		RawPath:  encodedPath,
		RawQuery: "",
	}
	return u, nil
}

func (s *s3Filesystem) request(ctx context.Context, method, key string, body io.Reader, contentLength int64, payloadHash string) (*http.Response, error) {
	u, err := s.objectURL(key)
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
	}
	if err := signAWSRequest(req, payloadHash, s.opts.region, "s3", s.creds, s.now(), nil); err != nil {
		return nil, err
	}
	return s.client.Do(req)
}

func s3ResponseError(resp *http.Response, method, key string) error {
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
		detail += apiErr.Message
	}
	if detail == "" {
		detail = strings.TrimSpace(string(data))
	}
	if detail == "" {
		detail = resp.Status
	}
	return fmt.Errorf("S3 %s %s failed (HTTP %d): %s", method, key, resp.StatusCode, detail)
}

func drainAndClose(body io.ReadCloser) {
	_, _ = io.Copy(io.Discard, io.LimitReader(body, 64<<10))
	_ = body.Close()
}

// PutFile uploads localPath as a single S3 object under remoteName.
func (s *s3Filesystem) PutFile(ctx context.Context, localPath, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := s.objectKey(remoteName)
	if err != nil {
		return err
	}
	f, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open local file: %w", err)
	}
	defer f.Close()
	hasher := sha256.New()
	size, err := io.Copy(hasher, f)
	if err != nil {
		return fmt.Errorf("hash local file: %w", err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return fmt.Errorf("rewind local file: %w", err)
	}
	payloadHash := hex.EncodeToString(hasher.Sum(nil))
	resp, err := s.request(ctx, http.MethodPut, key, f, size, payloadHash)
	if err != nil {
		return fmt.Errorf("upload to S3: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s3ResponseError(resp, http.MethodPut, key)
	}
	drainAndClose(resp.Body)
	return nil
}

// GetFile downloads remoteName from the bucket into localPath.
func (s *s3Filesystem) GetFile(ctx context.Context, remoteName, localPath string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := s.objectKey(remoteName)
	if err != nil {
		return err
	}
	resp, err := s.request(ctx, http.MethodGet, key, nil, 0, emptyPayloadSHA256)
	if err != nil {
		return fmt.Errorf("download from S3: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return s3ResponseError(resp, http.MethodGet, key)
	}
	defer resp.Body.Close()
	out, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("create local file: %w", err)
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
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

// OpenReader streams a stored object.
func (s *s3Filesystem) OpenReader(ctx context.Context, remoteName string) (io.ReadCloser, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key, err := s.objectKey(remoteName)
	if err != nil {
		return nil, err
	}
	resp, err := s.request(ctx, http.MethodGet, key, nil, 0, emptyPayloadSHA256)
	if err != nil {
		return nil, fmt.Errorf("download from S3: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, s3ResponseError(resp, http.MethodGet, key)
	}
	return resp.Body, nil
}

// DeleteFile removes remoteName from the bucket. Missing objects are ignored.
func (s *s3Filesystem) DeleteFile(ctx context.Context, remoteName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := s.objectKey(remoteName)
	if err != nil {
		return err
	}
	resp, err := s.request(ctx, http.MethodDelete, key, nil, 0, emptyPayloadSHA256)
	if err != nil {
		return fmt.Errorf("delete from S3: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		drainAndClose(resp.Body)
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s3ResponseError(resp, http.MethodDelete, key)
	}
	drainAndClose(resp.Body)
	return nil
}

// Exists reports whether remoteName is present in the bucket.
func (s *s3Filesystem) Exists(ctx context.Context, remoteName string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	key, err := s.objectKey(remoteName)
	if err != nil {
		return false, err
	}
	resp, err := s.request(ctx, http.MethodHead, key, nil, 0, emptyPayloadSHA256)
	if err != nil {
		return false, fmt.Errorf("check S3 object: %w", err)
	}
	defer drainAndClose(resp.Body)
	switch resp.StatusCode {
	case http.StatusOK:
		return true, nil
	case http.StatusNotFound:
		return false, nil
	default:
		return false, fmt.Errorf("S3 HEAD %s failed (HTTP %d)", key, resp.StatusCode)
	}
}

// TestConnection writes a probe object, reads it back and deletes it.
func (s *s3Filesystem) TestConnection(ctx context.Context) error {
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
	if err := s.PutFile(ctx, probePath, remoteName); err != nil {
		return fmt.Errorf("bucket is not writable: %w", err)
	}
	var deleted bool
	defer func() {
		if !deleted {
			_ = s.DeleteFile(context.Background(), remoteName)
		}
	}()
	reader, err := s.OpenReader(ctx, remoteName)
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
	if err := s.DeleteFile(ctx, remoteName); err != nil {
		return fmt.Errorf("delete probe: %w", err)
	}
	return nil
}
