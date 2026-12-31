package api

import (
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"databasement/internal/engine"
	"databasement/internal/jobs"
	"databasement/internal/model"
)

type volumeInput struct {
	Name   string         `json:"name"`
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
}

func validateVolumeInput(orgID string, existing *model.Volume, in *volumeInput) (*model.Volume, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, &jobs.ValidationError{Message: "The name field is required."}
	}
	volType := strings.TrimSpace(in.Type)
	if existing != nil {
		if volType == "" {
			volType = existing.Type
		}
		if volType != existing.Type {
			return nil, &jobs.ValidationError{Message: "The volume type cannot be changed."}
		}
	}
	if volType == "" {
		volType = string(model.VolumeLocal)
	}
	switch model.VolumeType(volType) {
	case model.VolumeLocal, model.VolumeS3, model.VolumeSFTP, model.VolumeFTP, model.VolumeAzure, model.VolumeGDrive:
	default:
		return nil, &jobs.ValidationError{Message: fmt.Sprintf("Volume type %q is not supported at the moment.", volType)}
	}
	cfg := map[string]any{}
	if existing != nil {
		for k, v := range existing.Config {
			cfg[k] = v
		}
	}
	for k, v := range in.Config {
		// Blank sensitive fields keep the stored secret on update.
		if existing != nil && v == "" && isSensitiveField(model.VolumeType(volType), k) {
			continue
		}
		cfg[k] = v
	}
	if err := applyVolumeQuotaConfig(cfg, in.Config); err != nil {
		return nil, err
	}
	switch model.VolumeType(volType) {
	case model.VolumeLocal:
		path, _ := cfg["path"].(string)
		path = strings.TrimSpace(path)
		if path == "" {
			return nil, &jobs.ValidationError{Message: "The path field is required."}
		}
		cfg["path"] = path
	case model.VolumeS3:
		if err := normalizeS3Config(cfg); err != nil {
			return nil, err
		}
	case model.VolumeSFTP:
		if existing != nil {
			// Blank sensitive fields are skipped by the merge loop above, so
			// switching between password and private key auth would leave both
			// credentials set. Drop the old one when the other is submitted.
			submittedPassword, _ := in.Config["password"].(string)
			submittedKey, _ := in.Config["private_key"].(string)
			switch {
			case strings.TrimSpace(submittedKey) != "" && strings.TrimSpace(submittedPassword) == "":
				delete(cfg, "password")
			case strings.TrimSpace(submittedPassword) != "" && strings.TrimSpace(submittedKey) == "":
				delete(cfg, "private_key")
				if p, _ := in.Config["key_passphrase"].(string); strings.TrimSpace(p) == "" {
					delete(cfg, "key_passphrase")
				}
			}
		}
		if err := normalizeSftpConfig(cfg); err != nil {
			return nil, err
		}
	case model.VolumeFTP:
		if err := normalizeFtpConfig(cfg); err != nil {
			return nil, err
		}
	case model.VolumeAzure:
		if err := normalizeAzureConfig(cfg); err != nil {
			return nil, err
		}
	case model.VolumeGDrive:
		if err := normalizeGDriveConfig(cfg); err != nil {
			return nil, err
		}
	}
	vol := &model.Volume{
		OrganizationID: orgID,
		Name:           name,
		Type:           volType,
		Config:         cfg,
	}
	if existing != nil {
		vol.ID = existing.ID
	}
	return vol, nil
}

func isSensitiveField(volType model.VolumeType, key string) bool {
	for _, f := range volType.SensitiveFields() {
		if f == key {
			return true
		}
	}
	return false
}

func sftpConfigString(cfg map[string]any, key string) (string, error) {
	raw, ok := cfg[key]
	if !ok || raw == nil {
		return "", nil
	}
	// Accept both string and integral number types (JSON decodes numbers as float64).
	value := ""
	switch v := raw.(type) {
	case string:
		value = v
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v != math.Trunc(v) {
			return "", &jobs.ValidationError{Message: fmt.Sprintf("The %s field must be a whole number.", key)}
		}
		value = strconv.FormatFloat(v, 'f', 0, 64)
	case int:
		value = strconv.Itoa(v)
	case int64:
		value = strconv.FormatInt(v, 10)
	default:
		return "", &jobs.ValidationError{Message: fmt.Sprintf("The %s field must be a string or number.", key)}
	}
	return value, nil
}

func normalizeSftpConfig(cfg map[string]any) error {
	host, err := sftpConfigString(cfg, "host")
	if err != nil {
		return err
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return &jobs.ValidationError{Message: "The host field is required."}
	}
	// Validate host is safe (no whitespace/control chars, simple hostname check)
	if len(host) > 255 {
		return &jobs.ValidationError{Message: "The host may not be greater than 255 characters."}
	}
	// Basic hostname validation: letters, digits, dots, colons, brackets, hyphens, underscores
	for _, r := range host {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == ':' || r == '[' || r == ']' || r == '-' || r == '_') {
			return &jobs.ValidationError{Message: "The host contains invalid characters."}
		}
	}
	cfg["host"] = host

	port, err := sftpConfigString(cfg, "port")
	if err != nil {
		return err
	}
	port = strings.TrimSpace(port)
	if port == "" {
		cfg["port"] = "22"
	} else {
		p, err := strconv.Atoi(port)
		if err != nil {
			return &jobs.ValidationError{Message: fmt.Sprintf("The port field must be an integer between 1 and 65535, got %q", port)}
		}
		if p < 1 || p > 65535 {
			return &jobs.ValidationError{Message: fmt.Sprintf("The port field must be an integer between 1 and 65535, got %d", p)}
		}
		cfg["port"] = port
	}

	username, err := sftpConfigString(cfg, "username")
	if err != nil {
		return err
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return &jobs.ValidationError{Message: "The username field is required."}
	}
	if len(username) > 255 {
		return &jobs.ValidationError{Message: "The username may not be greater than 255 characters."}
	}
	cfg["username"] = username

	password, err := sftpConfigString(cfg, "password")
	if err != nil {
		return err
	}
	if len(password) > 1000 {
		return &jobs.ValidationError{Message: "The password may not be greater than 1000 characters."}
	}

	privateKey, err := sftpConfigString(cfg, "private_key")
	if err != nil {
		return err
	}
	// Allow up to 10000 chars for private keys (RSA keys can be 1700-3300+ chars)
	if len(privateKey) > 10000 {
		return &jobs.ValidationError{Message: "The private_key may not be greater than 10000 characters."}
	}

	keyPassphrase, err := sftpConfigString(cfg, "key_passphrase")
	if err != nil {
		return err
	}
	if len(keyPassphrase) > 1000 {
		return &jobs.ValidationError{Message: "The key_passphrase may not be greater than 1000 characters."}
	}

	root, err := sftpConfigString(cfg, "root")
	if err != nil {
		return err
	}
	root = strings.TrimSpace(root)
	if root == "" {
		cfg["root"] = "/"
	} else {
		if len(root) > 500 {
			return &jobs.ValidationError{Message: "The root may not be greater than 500 characters."}
		}
		// Reject null bytes, carriage returns
		if strings.ContainsRune(root, '\x00') || strings.ContainsRune(root, '\r') {
			return &jobs.ValidationError{Message: "The root contains invalid characters."}
		}
		if strings.Contains(root, "..") {
			return &jobs.ValidationError{Message: "The root must not contain path traversal sequences (..)."}

		}
		if strings.Contains(root, `\`) {
			return &jobs.ValidationError{Message: "The root must not contain backslashes."}
		}
		cfg["root"] = root
	}

	timeout, err := sftpConfigString(cfg, "timeout")
	if err != nil {
		return err
	}
	timeout = strings.TrimSpace(timeout)
	if timeout == "" {
		cfg["timeout"] = "10"
	} else {
		t, err := strconv.Atoi(timeout)
		if err != nil {
			return &jobs.ValidationError{Message: fmt.Sprintf("The timeout field must be an integer between 1 and 300 seconds, got %q", timeout)}
		}
		if t < 1 || t > 300 {
			return &jobs.ValidationError{Message: fmt.Sprintf("The timeout field must be an integer between 1 and 300 seconds, got %d", t)}
		}
		cfg["timeout"] = timeout
	}

	// Require exactly one of password or private_key (but not both)
	if password == "" && privateKey == "" {
		return &jobs.ValidationError{Message: "Either password or private_key must be provided."}
	}
	if password != "" && privateKey != "" {
		return &jobs.ValidationError{Message: "Either password or private_key must be provided, but not both."}
	}
	if password != "" {
		cfg["password"] = password
		delete(cfg, "private_key")
		delete(cfg, "key_passphrase")
	} else {
		cfg["private_key"] = privateKey
		delete(cfg, "password")
		if keyPassphrase == "" {
			delete(cfg, "key_passphrase")
		} else {
			cfg["key_passphrase"] = keyPassphrase
		}
	}

	return nil
}

func normalizeFtpConfig(cfg map[string]any) error {
	host, err := sftpConfigString(cfg, "host")
	if err != nil {
		return err
	}
	host = strings.TrimSpace(host)
	if host == "" {
		return &jobs.ValidationError{Message: "The host field is required."}
	}
	if len(host) > 255 {
		return &jobs.ValidationError{Message: "The host may not be greater than 255 characters."}
	}
	for _, r := range host {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == ':' || r == '[' || r == ']' || r == '-' || r == '_') {
			return &jobs.ValidationError{Message: "The host contains invalid characters."}
		}
	}
	cfg["host"] = host

	port, err := sftpConfigString(cfg, "port")
	if err != nil {
		return err
	}
	port = strings.TrimSpace(port)
	if port == "" {
		cfg["port"] = "21"
	} else {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return &jobs.ValidationError{Message: fmt.Sprintf("The port field must be an integer between 1 and 65535, got %q", port)}
		}
		cfg["port"] = port
	}

	username, err := sftpConfigString(cfg, "username")
	if err != nil {
		return err
	}
	username = strings.TrimSpace(username)
	if username == "" {
		return &jobs.ValidationError{Message: "The username field is required."}
	}
	if len(username) > 255 {
		return &jobs.ValidationError{Message: "The username may not be greater than 255 characters."}
	}
	cfg["username"] = username

	password, err := sftpConfigString(cfg, "password")
	if err != nil {
		return err
	}
	if password == "" {
		return &jobs.ValidationError{Message: "The password field is required."}
	}
	if len(password) > 1000 {
		return &jobs.ValidationError{Message: "The password may not be greater than 1000 characters."}
	}
	cfg["password"] = password

	root, err := sftpConfigString(cfg, "root")
	if err != nil {
		return err
	}
	root = strings.TrimSpace(root)
	if root == "" {
		cfg["root"] = "/"
	} else {
		if len(root) > 500 {
			return &jobs.ValidationError{Message: "The root may not be greater than 500 characters."}
		}
		if strings.ContainsRune(root, '\x00') || strings.ContainsRune(root, '\r') {
			return &jobs.ValidationError{Message: "The root contains invalid characters."}
		}
		if strings.Contains(root, "..") {
			return &jobs.ValidationError{Message: "The root must not contain path traversal sequences (..)."}
		}
		if strings.Contains(root, `\`) {
			return &jobs.ValidationError{Message: "The root must not contain backslashes."}
		}
		cfg["root"] = root
	}

	timeout, err := sftpConfigString(cfg, "timeout")
	if err != nil {
		return err
	}
	timeout = strings.TrimSpace(timeout)
	if timeout == "" {
		cfg["timeout"] = "90"
	} else {
		t, err := strconv.Atoi(timeout)
		if err != nil || t < 1 || t > 300 {
			return &jobs.ValidationError{Message: fmt.Sprintf("The timeout field must be an integer between 1 and 300 seconds, got %q", timeout)}
		}
		cfg["timeout"] = timeout
	}

	ssl, err := ftpConfigBool(cfg, "ssl", false)
	if err != nil {
		return err
	}
	passive, err := ftpConfigBool(cfg, "passive", true)
	if err != nil {
		return err
	}
	cfg["ssl"] = ssl
	cfg["passive"] = passive
	return nil
}

func ftpConfigBool(cfg map[string]any, key string, fallback bool) (bool, error) {
	raw, ok := cfg[key]
	if !ok || raw == nil || raw == "" {
		return fallback, nil
	}
	switch value := raw.(type) {
	case bool:
		return value, nil
	case string:
		parsed, err := strconv.ParseBool(strings.TrimSpace(value))
		if err != nil {
			return false, &jobs.ValidationError{Message: fmt.Sprintf("The %s field must be true or false.", key)}
		}
		return parsed, nil
	default:
		return false, &jobs.ValidationError{Message: fmt.Sprintf("The %s field must be true or false.", key)}
	}
}

func s3ConfigString(cfg map[string]any, key string) (string, error) {
	raw, ok := cfg[key]
	if !ok || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", &jobs.ValidationError{Message: fmt.Sprintf("The %s field must be a string.", key)}
	}
	return value, nil
}

func normalizeS3Config(cfg map[string]any) error {
	bucket, err := s3ConfigString(cfg, "bucket")
	if err != nil {
		return err
	}
	bucket = strings.TrimSpace(bucket)
	if bucket == "" {
		return &jobs.ValidationError{Message: "The bucket field is required."}
	}
	if len(bucket) > 255 {
		return &jobs.ValidationError{Message: "The bucket may not be greater than 255 characters."}
	}
	if strings.ContainsAny(bucket, "/\\?#\x00 \t\r\n") {
		return &jobs.ValidationError{Message: "The bucket field contains invalid characters."}
	}
	cfg["bucket"] = bucket

	region, err := s3ConfigString(cfg, "region")
	if err != nil {
		return err
	}
	region = strings.TrimSpace(region)
	if region == "" {
		return &jobs.ValidationError{Message: "The region field is required."}
	}
	if len(region) > 255 {
		return &jobs.ValidationError{Message: "The region may not be greater than 255 characters."}
	}
	if strings.ContainsAny(region, "/\\?#\x00 \t\r\n") {
		return &jobs.ValidationError{Message: "The region field contains invalid characters."}
	}
	cfg["region"] = region

	prefix, err := s3ConfigString(cfg, "prefix")
	if err != nil {
		return err
	}
	prefix = strings.TrimSpace(prefix)
	if len(prefix) > 255 {
		return &jobs.ValidationError{Message: "The prefix may not be greater than 255 characters."}
	}
	if strings.ContainsRune(prefix, '\x00') {
		return &jobs.ValidationError{Message: "The prefix must not contain null bytes."}
	}
	if strings.Contains(prefix, "..") {
		return &jobs.ValidationError{Message: "The prefix must not contain path traversal sequences (..)."}
	}
	if strings.Contains(prefix, `\`) {
		return &jobs.ValidationError{Message: "The prefix must not contain backslashes."}
	}
	if strings.HasPrefix(prefix, "/") {
		return &jobs.ValidationError{Message: "The prefix must be a relative path."}
	}
	cfg["prefix"] = strings.TrimRight(prefix, "/")

	accessKey, err := s3ConfigString(cfg, "access_key_id")
	if err != nil {
		return err
	}
	accessKey = strings.TrimSpace(accessKey)
	if len(accessKey) > 255 {
		return &jobs.ValidationError{Message: "The access_key_id may not be greater than 255 characters."}
	}
	secret, err := s3ConfigString(cfg, "secret_access_key")
	if err != nil {
		return err
	}
	if len(secret) > 1000 {
		return &jobs.ValidationError{Message: "The secret_access_key may not be greater than 1000 characters."}
	}
	if (accessKey == "") != (secret == "") {
		return &jobs.ValidationError{Message: "Both access_key_id and secret_access_key must be provided together."}
	}
	cfg["access_key_id"] = accessKey
	if secret == "" {
		delete(cfg, "secret_access_key")
	} else {
		cfg["secret_access_key"] = secret
	}

	for _, key := range []string{"custom_endpoint", "public_endpoint", "sts_endpoint"} {
		value, err := s3ConfigString(cfg, key)
		if err != nil {
			return err
		}
		value = strings.TrimSpace(value)
		if value == "" {
			delete(cfg, key)
			continue
		}
		if err := validateS3EndpointURL(value); err != nil {
			return &jobs.ValidationError{Message: fmt.Sprintf("The %s field %s.", key, err.Error())}
		}
		cfg[key] = value
	}

	pathStyle := false
	if raw, ok := cfg["use_path_style_endpoint"]; ok && raw != nil {
		switch value := raw.(type) {
		case bool:
			pathStyle = value
		case string:
			parsed, err := strconv.ParseBool(strings.TrimSpace(value))
			if err != nil {
				return &jobs.ValidationError{Message: "The use_path_style_endpoint field must be true or false."}
			}
			pathStyle = parsed
		default:
			return &jobs.ValidationError{Message: "The use_path_style_endpoint field must be true or false."}
		}
	}
	cfg["use_path_style_endpoint"] = pathStyle

	for _, key := range []string{"custom_role_arn", "role_session_name"} {
		value, err := s3ConfigString(cfg, key)
		if err != nil {
			return err
		}
		value = strings.TrimSpace(value)
		if len(value) > 255 {
			return &jobs.ValidationError{Message: fmt.Sprintf("The %s may not be greater than 255 characters.", key)}
		}
		if value == "" {
			delete(cfg, key)
		} else {
			cfg[key] = value
		}
	}
	return nil
}

func gdriveConfigString(cfg map[string]any, key string) (string, error) {
	raw, ok := cfg[key]
	if !ok || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", &jobs.ValidationError{Message: fmt.Sprintf("The %s field must be a string.", key)}
	}
	return value, nil
}

func normalizeGDriveConfig(cfg map[string]any) error {
	required := []struct {
		key   string
		label string
		max   int
		trim  bool
	}{
		{"client_id", "client_id", 255, true},
		{"client_secret", "client_secret", 1000, true},
		{"refresh_token", "refresh_token", 2000, true},
	}
	for _, field := range required {
		value, err := gdriveConfigString(cfg, field.key)
		if err != nil {
			return err
		}
		if field.trim {
			value = strings.TrimSpace(value)
		}
		if value == "" {
			return &jobs.ValidationError{Message: fmt.Sprintf("The %s field is required.", field.label)}
		}
		if len(value) > field.max {
			return &jobs.ValidationError{Message: fmt.Sprintf("The %s may not be greater than %d characters.", field.label, field.max)}
		}
		cfg[field.key] = value
	}

	folderID, err := gdriveConfigString(cfg, "folder_id")
	if err != nil {
		return err
	}
	folderID = strings.TrimSpace(folderID)
	if folderID == "" {
		delete(cfg, "folder_id")
		return nil
	}
	if len(folderID) > 255 {
		return &jobs.ValidationError{Message: "The folder_id may not be greater than 255 characters."}
	}
	for _, r := range folderID {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return &jobs.ValidationError{Message: "The folder_id contains invalid characters."}
		}
	}
	cfg["folder_id"] = folderID
	return nil
}

func normalizeAzureConfig(cfg map[string]any) error {
	connectionString, err := s3ConfigString(cfg, "connection_string")
	if err != nil {
		return err
	}
	connectionString = strings.TrimSpace(connectionString)
	if len(connectionString) > 4000 {
		return &jobs.ValidationError{Message: "The connection_string may not be greater than 4000 characters."}
	}
	if connectionString != "" {
		if _, err := engine.ParseAzureConnectionString(connectionString); err != nil {
			return &jobs.ValidationError{Message: fmt.Sprintf("The connection_string field is invalid: %s.", err.Error())}
		}
		cfg["connection_string"] = connectionString
	} else {
		delete(cfg, "connection_string")
	}

	accountName, err := s3ConfigString(cfg, "account_name")
	if err != nil {
		return err
	}
	accountName = strings.TrimSpace(accountName)
	if accountName == "" && connectionString == "" {
		return &jobs.ValidationError{Message: "The account_name field is required."}
	}
	if len(accountName) > 255 {
		return &jobs.ValidationError{Message: "The account_name may not be greater than 255 characters."}
	}
	if strings.ContainsAny(accountName, "/\\?#\x00 \t\r\n") {
		return &jobs.ValidationError{Message: "The account_name field contains invalid characters."}
	}
	cfg["account_name"] = accountName

	accountKey, err := s3ConfigString(cfg, "account_key")
	if err != nil {
		return err
	}
	if accountKey == "" && connectionString == "" {
		return &jobs.ValidationError{Message: "The account_key field is required."}
	}
	if len(accountKey) > 1000 {
		return &jobs.ValidationError{Message: "The account_key may not be greater than 1000 characters."}
	}
	if accountKey == "" {
		delete(cfg, "account_key")
	} else {
		cfg["account_key"] = accountKey
	}

	container, err := s3ConfigString(cfg, "container")
	if err != nil {
		return err
	}
	container = strings.TrimSpace(container)
	if container == "" {
		return &jobs.ValidationError{Message: "The container field is required."}
	}
	if len(container) > 255 {
		return &jobs.ValidationError{Message: "The container may not be greater than 255 characters."}
	}
	if strings.ContainsAny(container, "/\\?#\x00 \t\r\n") {
		return &jobs.ValidationError{Message: "The container field contains invalid characters."}
	}
	cfg["container"] = container

	prefix, err := s3ConfigString(cfg, "prefix")
	if err != nil {
		return err
	}
	prefix = strings.TrimSpace(prefix)
	if len(prefix) > 255 {
		return &jobs.ValidationError{Message: "The prefix may not be greater than 255 characters."}
	}
	if strings.ContainsRune(prefix, '\x00') {
		return &jobs.ValidationError{Message: "The prefix must not contain null bytes."}
	}
	if strings.Contains(prefix, "..") {
		return &jobs.ValidationError{Message: "The prefix must not contain path traversal sequences (..)."}
	}
	if strings.Contains(prefix, `\`) {
		return &jobs.ValidationError{Message: "The prefix must not contain backslashes."}
	}
	if strings.HasPrefix(prefix, "/") {
		return &jobs.ValidationError{Message: "The prefix must be a relative path."}
	}
	cfg["prefix"] = strings.TrimRight(prefix, "/")

	endpointSuffix, err := s3ConfigString(cfg, "endpoint_suffix")
	if err != nil {
		return err
	}
	endpointSuffix = strings.TrimSpace(endpointSuffix)
	if endpointSuffix == "" {
		endpointSuffix = "core.windows.net"
	}
	if len(endpointSuffix) > 255 {
		return &jobs.ValidationError{Message: "The endpoint_suffix may not be greater than 255 characters."}
	}
	if strings.ContainsAny(endpointSuffix, "/\\?#\x00 \t\r\n") {
		return &jobs.ValidationError{Message: "The endpoint_suffix field contains invalid characters."}
	}
	cfg["endpoint_suffix"] = endpointSuffix

	endpoint, err := s3ConfigString(cfg, "endpoint")
	if err != nil {
		return err
	}
	endpoint = strings.TrimSpace(endpoint)
	if endpoint == "" {
		delete(cfg, "endpoint")
	} else {
		if err := validateS3EndpointURL(endpoint); err != nil {
			return &jobs.ValidationError{Message: fmt.Sprintf("The endpoint field %s.", err.Error())}
		}
		cfg["endpoint"] = endpoint
	}
	return nil
}

func validateS3EndpointURL(raw string) error {
	if len(raw) > 255 {
		return fmt.Errorf("may not be greater than 255 characters")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" || strings.Contains(u.Host, "%") {
		return fmt.Errorf("must be a valid URL including a scheme and host")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("must use the http or https scheme")
	}
	if isMetadataHost(u.Hostname()) {
		return fmt.Errorf("must not resolve to a link-local or instance metadata address")
	}
	return nil
}

func isMetadataHost(host string) bool {
	ip := net.ParseIP(strings.Trim(host, "[]"))
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 169 && v4[1] == 254 {
			return true
		}
		return v4[0] == 100 && v4[1] == 100 && v4[2] == 100 && v4[3] == 200
	}
	ip16 := ip.To16()
	if ip16 == nil {
		return false
	}
	return (ip16[0] == 0xfe && (ip16[1]&0xc0) == 0x80) || ip.Equal(net.ParseIP("fd00:ec2::254"))
}

// applyVolumeQuotaConfig validates and normalizes the optional storage quota
// keys in a volume config. A blank or null limit removes both quota keys, and
// the notify-only flag is dropped when no limit is configured.
func applyVolumeQuotaConfig(cfg, submitted map[string]any) error {
	if raw, ok := submitted[model.VolumeConfigMaxStorageBytes]; ok {
		if model.IsBlankStorageLimit(raw) {
			delete(cfg, model.VolumeConfigMaxStorageBytes)
		} else {
			limit, err := model.ParseMaxStorageBytes(raw)
			if err != nil {
				return &jobs.ValidationError{Message: err.Error()}
			}
			cfg[model.VolumeConfigMaxStorageBytes] = limit
		}
	}
	if raw, ok := cfg[model.VolumeConfigMaxStorageBytes]; ok {
		if model.IsBlankStorageLimit(raw) {
			delete(cfg, model.VolumeConfigMaxStorageBytes)
		} else if _, submittedNow := submitted[model.VolumeConfigMaxStorageBytes]; !submittedNow {
			limit, err := model.ParseMaxStorageBytes(raw)
			if err != nil {
				delete(cfg, model.VolumeConfigMaxStorageBytes)
			} else {
				cfg[model.VolumeConfigMaxStorageBytes] = limit
			}
		}
	}
	if _, hasLimit := cfg[model.VolumeConfigMaxStorageBytes]; !hasLimit {
		delete(cfg, model.VolumeConfigMaxStorageNotifyOnly)
		return nil
	}
	if raw, ok := submitted[model.VolumeConfigMaxStorageNotifyOnly]; ok {
		notifyOnly, err := model.ParseStorageNotifyOnly(raw)
		if err != nil {
			return &jobs.ValidationError{Message: err.Error()}
		}
		if notifyOnly {
			cfg[model.VolumeConfigMaxStorageNotifyOnly] = true
		} else {
			delete(cfg, model.VolumeConfigMaxStorageNotifyOnly)
		}
	} else if raw, ok := cfg[model.VolumeConfigMaxStorageNotifyOnly]; ok {
		notifyOnly, err := model.ParseStorageNotifyOnly(raw)
		if err != nil || !notifyOnly {
			delete(cfg, model.VolumeConfigMaxStorageNotifyOnly)
		} else {
			cfg[model.VolumeConfigMaxStorageNotifyOnly] = true
		}
	}
	return nil
}

func (s *Server) handleListVolumes(w http.ResponseWriter, r *http.Request, p *principal) {
	volumes, err := s.deps.Store.ListVolumes(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	redactVolumes(volumes)
	if volumes == nil {
		volumes = []model.Volume{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"volumes": volumes})
}

func (s *Server) handleCreateVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	var in volumeInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	vol, err := validateVolumeInput(p.OrgID, nil, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.CreateVolume(vol); err != nil {
		s.writeErr(w, err)
		return
	}
	created, err := s.deps.Store.GetVolume(p.OrgID, vol.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	vols := []model.Volume{*created}
	redactVolumes(vols)
	writeJSON(w, http.StatusCreated, map[string]any{"volume": vols[0]})
}

func (s *Server) handleUpdateVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	existing, err := s.deps.Store.GetVolume(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	var in volumeInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	vol, err := validateVolumeInput(p.OrgID, existing, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.UpdateVolume(vol); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetVolume(p.OrgID, existing.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	vols := []model.Volume{*updated}
	redactVolumes(vols)
	writeJSON(w, http.StatusOK, map[string]any{"volume": vols[0]})
}

func (s *Server) handleDeleteVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	id := r.PathValue("id")
	if _, err := s.deps.Store.GetVolume(p.OrgID, id); err != nil {
		s.writeErr(w, err)
		return
	}
	hasSnapshots, err := s.deps.Store.VolumeHasSnapshots(id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if hasSnapshots {
		writeValidation(w, "This volume still stores snapshot files, so it cannot be deleted.")
		return
	}
	inUse, err := s.deps.Store.BackupUsesVolume(id)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if inUse {
		writeValidation(w, "This volume is attached to one or more backup configurations.")
		return
	}
	if err := s.deps.Store.DeleteVolume(p.OrgID, id); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestVolume(w http.ResponseWriter, r *http.Request, p *principal) {
	vol, err := s.deps.Store.GetVolume(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := engine.TestVolume(r.Context(), jobs.VolumeConfig(vol)); err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"success": false, "message": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"success": true, "message": "Volume is writable."})
}
