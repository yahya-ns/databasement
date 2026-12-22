package api

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"databasement/internal/engine"
	"databasement/internal/jobs"
	"databasement/internal/model"
	"databasement/internal/store"
)

var (
	safeHostPattern   = regexp.MustCompile(`\A[A-Za-z0-9._:\[\]-]+\z`)
	socketPathPattern = regexp.MustCompile(`\A/[A-Za-z0-9._/-]*\z`)
)

type backupInput struct {
	BackupScheduleID       *string  `json:"backup_schedule_id"`
	Path                   string   `json:"path"`
	RetentionPolicy        string   `json:"retention_policy"`
	RetentionDays          int      `json:"retention_days"`
	GfsKeepDaily           int      `json:"gfs_keep_daily"`
	GfsKeepWeekly          int      `json:"gfs_keep_weekly"`
	GfsKeepMonthly         int      `json:"gfs_keep_monthly"`
	DatabaseSelectionMode  string   `json:"database_selection_mode"`
	DatabaseNames          []string `json:"database_names"`
	DatabaseIncludePattern string   `json:"database_include_pattern"`
	ExcludedTables         []string `json:"excluded_tables"`
	CompressionType        string   `json:"compression_type"`
	CompressionLevel       int      `json:"compression_level"`
	VolumeIDs              []string `json:"volume_ids"`
}

type sshInput struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password"`
	PrivateKey string `json:"private_key"`
}

type serverInput struct {
	ID                           string         `json:"id"`
	Name                         string         `json:"name"`
	DatabaseType                 string         `json:"database_type"`
	Host                         string         `json:"host"`
	Port                         int            `json:"port"`
	Username                     string         `json:"username"`
	Password                     string         `json:"password"`
	Description                  string         `json:"description"`
	BackupsEnabled               *bool          `json:"backups_enabled"`
	AgentID                      *string        `json:"agent_id"`
	ExtraConfig                  map[string]any `json:"extra_config"`
	SSH                          *sshInput      `json:"ssh"`
	Backup                       *backupInput   `json:"backup"`
	NotificationTrigger          string         `json:"notification_trigger"`
	NotificationChannelSelection string         `json:"notification_channel_selection"`
	NotificationChannelIDs       []string       `json:"notification_channel_ids"`
}

// mergeSecretsIntoInput fills blank secret fields from the stored server so
// editing a server never wipes a password or SSH key unless SSH is disabled.
func mergeSecretsIntoInput(existing *model.DatabaseServer, in *serverInput) {
	if existing == nil {
		return
	}
	if in.Password == "" {
		in.Password = existing.Password
	}
	if in.ExtraConfig == nil {
		in.ExtraConfig = existing.ExtraConfig
	}
	if in.SSH == nil {
		if existing.SSHConfigured() {
			in.SSH = &sshInput{
				Host:       existing.SSHHost,
				Port:       existing.SSHPort,
				Username:   existing.SSHUsername,
				Password:   existing.SSHPassword,
				PrivateKey: existing.SSHPrivateKey,
			}
		}
		return
	}
	if in.SSH.Password == "" {
		in.SSH.Password = existing.SSHPassword
	}
	if in.SSH.PrivateKey == "" {
		in.SSH.PrivateKey = existing.SSHPrivateKey
	}
}

func cleanStrings(values []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

func extraStringSlice(extra map[string]any, key string) []string {
	if extra == nil {
		return nil
	}
	switch v := extra[key].(type) {
	case []string:
		return cleanStrings(v)
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return cleanStrings(out)
	case string:
		return cleanStrings(strings.Split(strings.ReplaceAll(v, "\r\n", "\n"), "\n"))
	}
	return nil
}

func normalizeExtraConfig(extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range extra {
		out[k] = v
	}
	if _, ok := out["database_names"]; ok {
		out["database_names"] = extraStringSlice(extra, "database_names")
	}
	return out
}

func validateHost(dbType model.DatabaseType, host string) error {
	if host == "" {
		if dbType.IdentifiesByPath() {
			return nil
		}
		return &jobs.ValidationError{Message: "The host field is required."}
	}
	if strings.HasPrefix(host, "/") {
		if dbType != model.DatabaseMySQL && dbType != model.DatabasePostgres {
			return &jobs.ValidationError{Message: "The host must be a hostname or IP address."}
		}
		if !socketPathPattern.MatchString(host) {
			return &jobs.ValidationError{Message: "The host is not a valid socket path."}
		}
		return nil
	}
	if !safeHostPattern.MatchString(host) {
		return &jobs.ValidationError{Message: "The host contains invalid characters."}
	}
	return nil
}

// buildServer validates a server create/update payload and returns the model
// to persist along with its primary backup configuration.
func (s *Server) buildServer(orgID string, existing *model.DatabaseServer, in *serverInput, requireBackup bool) (*model.DatabaseServer, *model.Backup, []string, error) {
	mergeSecretsIntoInput(existing, in)
	name := strings.TrimSpace(in.Name)
	if name == "" {
		return nil, nil, nil, &jobs.ValidationError{Message: "The name field is required."}
	}
	if len(name) > 255 {
		return nil, nil, nil, &jobs.ValidationError{Message: "The name may not be greater than 255 characters."}
	}
	dbType := model.DatabaseType(strings.TrimSpace(in.DatabaseType))
	if !model.ValidDatabaseType(string(dbType)) {
		return nil, nil, nil, &jobs.ValidationError{Message: "The selected database type is invalid."}
	}
	host := strings.TrimSpace(in.Host)
	if err := validateHost(dbType, host); err != nil {
		return nil, nil, nil, err
	}
	port := in.Port
	if port < 0 || port > 65535 {
		return nil, nil, nil, &jobs.ValidationError{Message: "The port must be between 1 and 65535."}
	}
	if port == 0 && !dbType.IdentifiesByPath() {
		port = dbType.DefaultPort()
	}
	extra := normalizeExtraConfig(in.ExtraConfig)
	if dbType.IdentifiesByPath() && len(extraStringSlice(extra, "database_names")) == 0 && len(cleanStrings(in.BackupDatabaseNames())) == 0 {
		return nil, nil, nil, &jobs.ValidationError{Message: "Add at least one database file path."}
	}
	var agentID *string
	if in.AgentID != nil && strings.TrimSpace(*in.AgentID) != "" {
		id := strings.TrimSpace(*in.AgentID)
		if _, err := s.deps.Store.GetAgent(orgID, id); err != nil {
			if store.IsNotFound(err) {
				return nil, nil, nil, &jobs.ValidationError{Message: "The selected agent is invalid."}
			}
			return nil, nil, nil, err
		}
		agentID = &id
	}
	backupsEnabled := true
	if existing != nil {
		backupsEnabled = existing.BackupsEnabled
	}
	if in.BackupsEnabled != nil {
		backupsEnabled = *in.BackupsEnabled
	}
	srv := &model.DatabaseServer{
		OrganizationID: orgID,
		Name:           name,
		DatabaseType:   string(dbType),
		Host:           host,
		Port:           port,
		Username:       strings.TrimSpace(in.Username),
		Password:       in.Password,
		Description:    strings.TrimSpace(in.Description),
		BackupsEnabled: backupsEnabled,
		AgentID:        agentID,
		ExtraConfig:    extra,
	}
	if existing != nil {
		srv.ID = existing.ID
	}
	if in.SSH != nil {
		sshHost := strings.TrimSpace(in.SSH.Host)
		if sshHost != "" {
			if !safeHostPattern.MatchString(sshHost) {
				return nil, nil, nil, &jobs.ValidationError{Message: "The SSH host contains invalid characters."}
			}
			if strings.TrimSpace(in.SSH.Username) == "" {
				return nil, nil, nil, &jobs.ValidationError{Message: "The SSH username field is required."}
			}
			sshPort := in.SSH.Port
			if sshPort <= 0 {
				sshPort = 22
			}
			if sshPort > 65535 {
				return nil, nil, nil, &jobs.ValidationError{Message: "The SSH port must be between 1 and 65535."}
			}
			if in.SSH.Password == "" && in.SSH.PrivateKey == "" {
				return nil, nil, nil, &jobs.ValidationError{Message: "Provide an SSH password or private key."}
			}
			srv.SSHHost = sshHost
			srv.SSHPort = sshPort
			srv.SSHUsername = strings.TrimSpace(in.SSH.Username)
			srv.SSHPassword = in.SSH.Password
			srv.SSHPrivateKey = in.SSH.PrivateKey
		}
	}

	trigger := strings.TrimSpace(in.NotificationTrigger)
	if trigger == "" {
		trigger = string(model.NotificationTriggerFailure)
		if existing != nil && existing.NotificationTrigger != "" {
			trigger = existing.NotificationTrigger
		}
	}
	if !model.ValidNotificationTrigger(trigger) {
		return nil, nil, nil, &jobs.ValidationError{Message: "The selected notification trigger is invalid."}
	}
	selection := strings.TrimSpace(in.NotificationChannelSelection)
	if selection == "" {
		selection = string(model.NotificationChannelSelectionAll)
		if existing != nil && existing.NotificationChannelSelection != "" {
			selection = existing.NotificationChannelSelection
		}
	}
	if !model.ValidNotificationChannelSelection(selection) {
		return nil, nil, nil, &jobs.ValidationError{Message: "The selected notification channel selection is invalid."}
	}
	var channelIDs []string
	if in.NotificationChannelIDs != nil {
		channelIDs = cleanStrings(in.NotificationChannelIDs)
	} else if existing != nil {
		channelIDs = append([]string{}, existing.NotificationChannelIDs...)
	} else {
		channelIDs = []string{}
	}
	for _, cid := range channelIDs {
		if _, err := s.deps.Store.GetNotificationChannel(orgID, cid); err != nil {
			if store.IsNotFound(err) {
				return nil, nil, nil, &jobs.ValidationError{Message: "One or more selected notification channels do not exist."}
			}
			return nil, nil, nil, err
		}
	}
	srv.NotificationTrigger = trigger
	srv.NotificationChannelSelection = selection
	srv.NotificationChannelIDs = channelIDs

	if in.Backup == nil {
		if requireBackup {
			return nil, nil, nil, &jobs.ValidationError{Message: "Backup configuration is required."}
		}
		return srv, nil, nil, nil
	}
	var base *model.Backup
	if existing != nil && existing.Backup != nil {
		base = existing.Backup
	}
	backup, volumeIDs, err := s.validateBackup(orgID, base, in.Backup)
	if err != nil {
		return nil, nil, nil, err
	}
	return srv, backup, volumeIDs, nil
}

// BackupDatabaseNames returns database names supplied on the backup payload
// (used by path-based validation when extra_config has no paths).
func (in *serverInput) BackupDatabaseNames() []string {
	if in.Backup == nil {
		return nil
	}
	return in.Backup.DatabaseNames
}

func (s *Server) validateBackup(orgID string, existing *model.Backup, in *backupInput) (*model.Backup, []string, error) {
	b := &model.Backup{OrganizationID: orgID}
	if existing != nil {
		copied := *existing
		b = &copied
	}
	b.Path = strings.TrimSpace(in.Path)
	policy := strings.TrimSpace(in.RetentionPolicy)
	if policy == "" {
		policy = "days"
	}
	switch policy {
	case "days", "gfs", "forever":
	default:
		return nil, nil, &jobs.ValidationError{Message: "The selected retention policy is invalid."}
	}
	b.RetentionPolicy = policy
	if in.RetentionDays < 0 {
		return nil, nil, &jobs.ValidationError{Message: "Retention days cannot be negative."}
	}
	b.RetentionDays = in.RetentionDays
	if policy == "days" && b.RetentionDays == 0 {
		b.RetentionDays = 30
	}
	if in.GfsKeepDaily < 0 || in.GfsKeepWeekly < 0 || in.GfsKeepMonthly < 0 {
		return nil, nil, &jobs.ValidationError{Message: "GFS retention values cannot be negative."}
	}
	b.GfsKeepDaily, b.GfsKeepWeekly, b.GfsKeepMonthly = in.GfsKeepDaily, in.GfsKeepWeekly, in.GfsKeepMonthly
	if policy == "gfs" && b.GfsKeepDaily == 0 && b.GfsKeepWeekly == 0 && b.GfsKeepMonthly == 0 {
		return nil, nil, &jobs.ValidationError{Message: "Set at least one GFS retention tier (daily, weekly or monthly)."}
	}
	mode := strings.TrimSpace(in.DatabaseSelectionMode)
	if mode == "" {
		mode = "all"
	}
	switch mode {
	case "all", "selected", "pattern":
	default:
		return nil, nil, &jobs.ValidationError{Message: "The selected database selection mode is invalid."}
	}
	b.DatabaseSelectionMode = mode
	b.DatabaseNames = cleanStrings(in.DatabaseNames)
	b.ExcludedTables = cleanStrings(in.ExcludedTables)
	pattern := strings.TrimSpace(in.DatabaseIncludePattern)
	if mode == "pattern" {
		if pattern == "" {
			return nil, nil, &jobs.ValidationError{Message: "The database include pattern is required for pattern mode."}
		}
		if _, err := regexp.Compile(pattern); err != nil {
			return nil, nil, &jobs.ValidationError{Message: "The database include pattern is not a valid regular expression."}
		}
	}
	b.DatabaseIncludePattern = pattern
	if mode == "selected" && len(b.DatabaseNames) == 0 {
		return nil, nil, &jobs.ValidationError{Message: "Select at least one database."}
	}
	comp := strings.TrimSpace(in.CompressionType)
	if comp == "" {
		comp = "gzip"
	}
	if !model.ValidCompressionType(comp) {
		return nil, nil, &jobs.ValidationError{Message: "The selected compression type is invalid."}
	}
	level := in.CompressionLevel
	if level <= 0 {
		level = 6
	}
	maxLevel := model.CompressionType(comp).MaxLevel()
	if level > maxLevel {
		return nil, nil, &jobs.ValidationError{Message: "The compression level must be between 1 and " + strconv.Itoa(maxLevel) + "."}
	}
	b.CompressionType = comp
	b.CompressionLevel = level

	b.BackupScheduleID = nil
	if in.BackupScheduleID != nil && strings.TrimSpace(*in.BackupScheduleID) != "" {
		sid := strings.TrimSpace(*in.BackupScheduleID)
		if _, err := s.deps.Store.GetSchedule(orgID, sid); err != nil {
			if store.IsNotFound(err) {
				return nil, nil, &jobs.ValidationError{Message: "The selected backup schedule is invalid."}
			}
			return nil, nil, err
		}
		b.BackupScheduleID = &sid
	}

	volumeIDs := cleanStrings(in.VolumeIDs)
	if len(volumeIDs) == 0 {
		return nil, nil, &jobs.ValidationError{Message: "Select at least one storage volume."}
	}
	for _, vid := range volumeIDs {
		if _, err := s.deps.Store.GetVolume(orgID, vid); err != nil {
			if store.IsNotFound(err) {
				return nil, nil, &jobs.ValidationError{Message: "One or more selected volumes do not exist."}
			}
			return nil, nil, err
		}
	}
	return b, volumeIDs, nil
}

func redactVolumes(vols []model.Volume) {
	for i := range vols {
		fields := model.VolumeType(vols[i].Type).SensitiveFields()
		if len(fields) == 0 || vols[i].Config == nil {
			continue
		}
		cfg := make(map[string]any, len(vols[i].Config))
		for k, v := range vols[i].Config {
			cfg[k] = v
		}
		for _, field := range fields {
			if _, ok := cfg[field]; ok {
				cfg[field] = ""
			}
		}
		vols[i].Config = cfg
	}
}

func redactServer(srv *model.DatabaseServer) *model.DatabaseServer {
	if srv == nil {
		return nil
	}
	if srv.Backup != nil {
		redactVolumes(srv.Backup.Volumes)
	}
	return srv
}

// testDatabaseNames returns the database names relevant for a connection test.
func testDatabaseNames(srv *model.DatabaseServer) []string {
	return cleanStrings(append(extraStringSlice(srv.ExtraConfig, "database_names"), backupNames(srv.Backup)...))
}

func backupNames(b *model.Backup) []string {
	if b == nil {
		return nil
	}
	return b.DatabaseNames
}

// adHocServer builds a runtime server model from an unsaved form payload,
// reusing secrets from an existing saved server when one is referenced.
func (s *Server) adHocServer(orgID string, existing *model.DatabaseServer, in *serverInput) (*model.DatabaseServer, error) {
	mergeSecretsIntoInput(existing, in)
	dbType := model.DatabaseType(strings.TrimSpace(in.DatabaseType))
	if !model.ValidDatabaseType(string(dbType)) {
		return nil, &jobs.ValidationError{Message: "The selected database type is invalid."}
	}
	host := strings.TrimSpace(in.Host)
	if err := validateHost(dbType, host); err != nil {
		return nil, err
	}
	port := in.Port
	if port <= 0 && !dbType.IdentifiesByPath() {
		port = dbType.DefaultPort()
	}
	var agentID *string
	if in.AgentID != nil && strings.TrimSpace(*in.AgentID) != "" {
		id := strings.TrimSpace(*in.AgentID)
		if _, err := s.deps.Store.GetAgent(orgID, id); err != nil {
			if store.IsNotFound(err) {
				return nil, &jobs.ValidationError{Message: "The selected agent is invalid."}
			}
			return nil, err
		}
		agentID = &id
	}
	srv := &model.DatabaseServer{
		OrganizationID: orgID,
		Name:           strings.TrimSpace(in.Name),
		DatabaseType:   string(dbType),
		Host:           host,
		Port:           port,
		Username:       strings.TrimSpace(in.Username),
		Password:       in.Password,
		ExtraConfig:    normalizeExtraConfig(in.ExtraConfig),
		AgentID:        agentID,
	}
	if in.SSH != nil && strings.TrimSpace(in.SSH.Host) != "" {
		sshHost := strings.TrimSpace(in.SSH.Host)
		if !safeHostPattern.MatchString(sshHost) {
			return nil, &jobs.ValidationError{Message: "The SSH host contains invalid characters."}
		}
		sshPort := in.SSH.Port
		if sshPort <= 0 {
			sshPort = 22
		}
		srv.SSHHost = sshHost
		srv.SSHPort = sshPort
		srv.SSHUsername = strings.TrimSpace(in.SSH.Username)
		srv.SSHPassword = in.SSH.Password
		srv.SSHPrivateKey = in.SSH.PrivateKey
	}
	return srv, nil
}

func (s *Server) loadExistingForInput(orgID string, in *serverInput) (*model.DatabaseServer, error) {
	if strings.TrimSpace(in.ID) == "" {
		return nil, nil
	}
	existing, err := s.deps.Store.GetServer(orgID, strings.TrimSpace(in.ID))
	if err != nil {
		if store.IsNotFound(err) {
			return nil, nil
		}
		return nil, err
	}
	return existing, nil
}

// ---- Handlers ----

func (s *Server) handleListServers(w http.ResponseWriter, r *http.Request, p *principal) {
	servers, err := s.deps.Store.ListServers(p.OrgID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	for i := range servers {
		redactServer(&servers[i])
	}
	if servers == nil {
		servers = []model.DatabaseServer{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

func (s *Server) handleGetServer(w http.ResponseWriter, r *http.Request, p *principal) {
	srv, err := s.deps.Store.GetServer(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": redactServer(srv)})
}

func (s *Server) handleCreateServer(w http.ResponseWriter, r *http.Request, p *principal) {
	var in serverInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	srv, backup, volumeIDs, err := s.buildServer(p.OrgID, nil, &in, true)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if err := s.deps.Store.CreateServerWithBackup(srv, backup, volumeIDs); err != nil {
		s.writeErr(w, err)
		return
	}
	created, err := s.deps.Store.GetServer(p.OrgID, srv.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"server": redactServer(created)})
}

func (s *Server) handleUpdateServer(w http.ResponseWriter, r *http.Request, p *principal) {
	existing, err := s.deps.Store.GetServer(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	var in serverInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	srv, backup, volumeIDs, err := s.buildServer(p.OrgID, existing, &in, true)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	srv.ID = existing.ID
	if err := s.deps.Store.UpdateServerWithBackup(srv, backup, volumeIDs); err != nil {
		s.writeErr(w, err)
		return
	}
	updated, err := s.deps.Store.GetServer(p.OrgID, existing.ID)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"server": redactServer(updated)})
}

func (s *Server) handleDeleteServer(w http.ResponseWriter, r *http.Request, p *principal) {
	if err := s.deps.Store.DeleteServer(p.OrgID, r.PathValue("id")); err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestServer(w http.ResponseWriter, r *http.Request, p *principal) {
	srv, err := s.deps.Store.GetServer(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	sc := jobs.ServerConfig(srv)
	result, err := s.deps.Engine.TestConnection(r.Context(), &sc, testDatabaseNames(srv), nil)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleTestServerInput(w http.ResponseWriter, r *http.Request, p *principal) {
	var in serverInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	existing, err := s.loadExistingForInput(p.OrgID, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	srv, err := s.adHocServer(p.OrgID, existing, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	names := cleanStrings(append(extraStringSlice(srv.ExtraConfig, "database_names"), in.BackupDatabaseNames()...))
	sc := jobs.ServerConfig(srv)
	result, err := s.deps.Engine.TestConnection(r.Context(), &sc, names, nil)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleDiscoverServerInput(w http.ResponseWriter, r *http.Request, p *principal) {
	var in serverInput
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	existing, err := s.loadExistingForInput(p.OrgID, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	srv, err := s.adHocServer(p.OrgID, existing, &in)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	if srv.AgentID != nil {
		writeValidation(w, "Databases on agent-backed servers are discovered during a backup run.")
		return
	}
	dbType := model.DatabaseType(srv.DatabaseType)
	bc := engine.BackupConfig{DatabaseSelectionMode: "all"}
	if in.Backup != nil {
		bc.DatabaseNames = cleanStrings(in.Backup.DatabaseNames)
		bc.DatabaseSelectionMode = in.Backup.DatabaseSelectionMode
		bc.DatabaseIncludePattern = in.Backup.DatabaseIncludePattern
	}
	if dbType.IdentifiesByPath() {
		names := extraStringSlice(srv.ExtraConfig, "database_names")
		if len(bc.DatabaseNames) > 0 {
			names = bc.DatabaseNames
		}
		bc.DatabaseNames = names
	}
	names, err := s.deps.Jobs.DiscoverDatabases(r.Context(), jobs.ServerConfig(srv), bc)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"databases": names})
}

func (s *Server) handleServerBackup(w http.ResponseWriter, r *http.Request, p *principal) {
	srv, err := s.deps.Store.GetServer(p.OrgID, r.PathValue("id"))
	if err != nil {
		s.writeErr(w, err)
		return
	}
	var in struct {
		BackupID string `json:"backup_id"`
	}
	if err := decodeJSON(r, &in); err != nil {
		writeValidation(w, "Invalid request body.")
		return
	}
	backupID := strings.TrimSpace(in.BackupID)
	if backupID == "" && srv.Backup != nil {
		backupID = srv.Backup.ID
	}
	if backupID == "" {
		writeValidation(w, "This server has no backup configuration.")
		return
	}
	created, err := s.deps.Jobs.TriggerBackup(r.Context(), p.OrgID, backupID, &p.User.ID, "manual")
	if err != nil {
		s.writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"jobs": created})
}
