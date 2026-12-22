package api

import (
	"fmt"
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
	case model.VolumeLocal, model.VolumeS3:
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
