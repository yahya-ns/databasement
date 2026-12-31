// Package model holds the domain types shared by the store, API and engine.
package model

import (
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"
)

// TimeFormat is the canonical timestamp layout stored in SQLite: UTC, second
// precision, RFC 3339. Sorting by these strings orders chronologically.
const TimeFormat = time.RFC3339

// Now returns the current UTC timestamp in TimeFormat.
func Now() string {
	return time.Now().UTC().Format(TimeFormat)
}

// NewID returns a new ULID string.
func NewID() string {
	return ulid.Make().String()
}

// ParseTime parses a stored timestamp, returning the zero time on failure.
func ParseTime(value string) time.Time {
	t, _ := time.Parse(TimeFormat, value)
	return t
}

// DatabaseType enumerates the supported database engines.
type DatabaseType string

const (
	DatabaseMySQL    DatabaseType = "mysql"
	DatabasePostgres DatabaseType = "postgres"
	DatabaseSQLite   DatabaseType = "sqlite"
	DatabaseRedis    DatabaseType = "redis"
	DatabaseMongoDB  DatabaseType = "mongodb"
	DatabaseMSSQL    DatabaseType = "mssql"
	DatabaseFirebird DatabaseType = "firebird"
)

// DatabaseTypes lists every supported type in display order.
var DatabaseTypes = []DatabaseType{
	DatabaseMySQL, DatabasePostgres, DatabaseSQLite, DatabaseRedis,
	DatabaseMongoDB, DatabaseMSSQL, DatabaseFirebird,
}

// ValidDatabaseType reports whether value is a supported database type.
func ValidDatabaseType(value string) bool {
	for _, t := range DatabaseTypes {
		if string(t) == value {
			return true
		}
	}
	return false
}

// Label returns the human friendly name shown in the UI.
func (t DatabaseType) Label() string {
	switch t {
	case DatabaseMySQL:
		return "MySQL / MariaDB"
	case DatabasePostgres:
		return "PostgreSQL"
	case DatabaseSQLite:
		return "SQLite"
	case DatabaseRedis:
		return "Redis / Valkey"
	case DatabaseMongoDB:
		return "MongoDB"
	case DatabaseMSSQL:
		return "Microsoft SQL Server"
	case DatabaseFirebird:
		return "Firebird"
	default:
		return string(t)
	}
}

// DefaultPort returns the default TCP port for the type (0 when not networked).
func (t DatabaseType) DefaultPort() int {
	switch t {
	case DatabaseMySQL:
		return 3306
	case DatabasePostgres:
		return 5432
	case DatabaseRedis:
		return 6379
	case DatabaseMongoDB:
		return 27017
	case DatabaseMSSQL:
		return 1433
	case DatabaseFirebird:
		return 3050
	default:
		return 0
	}
}

// DumpExtension returns the file extension of the raw dump produced by the type.
func (t DatabaseType) DumpExtension(format string) string {
	switch t {
	case DatabasePostgres:
		if format == "custom" {
			return "dump"
		}
		return "sql"
	case DatabaseSQLite:
		return "db"
	case DatabaseRedis:
		return "rdb"
	case DatabaseMongoDB:
		return "archive"
	case DatabaseMSSQL:
		return "dacpac"
	case DatabaseFirebird:
		return "fbk"
	default:
		return "sql"
	}
}

// IdentifiesByPath reports whether databases of this type are selected by
// file path (SQLite, Firebird) rather than by name.
func (t DatabaseType) IdentifiesByPath() bool {
	return t == DatabaseSQLite || t == DatabaseFirebird
}

// WholeInstance reports whether the dump always covers the whole instance.
func (t DatabaseType) WholeInstance() bool {
	return t == DatabaseRedis
}

// SupportsRestore reports whether automated restore is available.
func (t DatabaseType) SupportsRestore() bool {
	return t != DatabaseRedis
}

// CompressionType enumerates supported archive compressors.
type CompressionType string

const (
	CompressionGzip      CompressionType = "gzip"
	CompressionZstd      CompressionType = "zstd"
	CompressionEncrypted CompressionType = "encrypted"
)

// ValidCompressionType reports whether value is a supported compressor.
func ValidCompressionType(value string) bool {
	return value == string(CompressionGzip) ||
		value == string(CompressionZstd) ||
		value == string(CompressionEncrypted)
}

// Extension returns the archive extension for the compressor.
func (c CompressionType) Extension() string {
	switch c {
	case CompressionZstd:
		return "zst"
	case CompressionEncrypted:
		return "7z"
	default:
		return "gz"
	}
}

// MaxLevel returns the highest accepted compression level.
func (c CompressionType) MaxLevel() int {
	if c == CompressionZstd {
		return 19
	}
	return 9
}

// VolumeType enumerates storage connector types.
type VolumeType string

const (
	VolumeLocal  VolumeType = "local"
	VolumeS3     VolumeType = "s3"
	VolumeSFTP   VolumeType = "sftp"
	VolumeFTP    VolumeType = "ftp"
	VolumeAzure  VolumeType = "azure"
	VolumeSMB    VolumeType = "smb"
	VolumeGDrive VolumeType = "gdrive"
)

// Label returns the display name of the volume type.
func (v VolumeType) Label() string {
	switch v {
	case VolumeLocal:
		return "Local Storage"
	case VolumeS3:
		return "Amazon S3"
	case VolumeSFTP:
		return "SFTP / SSH"
	case VolumeFTP:
		return "FTP"
	case VolumeAzure:
		return "Azure Blob Storage"
	case VolumeSMB:
		return "Samba / SMB"
	case VolumeGDrive:
		return "Google Drive"
	default:
		return string(v)
	}
}

// SensitiveFields lists the config keys encrypted at rest and blanked in API
// responses for a volume type.
func (v VolumeType) SensitiveFields() []string {
	switch v {
	case VolumeS3:
		return []string{"secret_access_key"}
	case VolumeSFTP:
		return []string{"password", "private_key", "key_passphrase"}
	case VolumeFTP, VolumeSMB:
		return []string{"password"}
	case VolumeAzure:
		return []string{"account_key", "connection_string"}
	case VolumeGDrive:
		return []string{"client_secret", "refresh_token"}
	default:
		return nil
	}
}

// Job status constants.
const (
	JobPending   = "pending"
	JobRunning   = "running"
	JobCompleted = "completed"
	JobFailed    = "failed"
	JobCancelled = "cancelled"
)

// Job kind constants.
const (
	JobKindBackup   = "backup"
	JobKindRestore  = "restore"
	JobKindDiscover = "discover"
	JobKindCleanup  = "cleanup"
)

// LegacyAgentJobKinds are the job kinds an agent that predates runner
// advertising can run. Agents that claim without job_types only receive these.
var LegacyAgentJobKinds = []string{JobKindBackup, JobKindDiscover}

// AllDatabasesName is the synthetic database name used for whole-instance
// dumps such as Redis.
const AllDatabasesName = "(all)"

// LogEntry is one structured log line attached to a job.
type LogEntry struct {
	Time    string         `json:"ts"`
	Level   string         `json:"level"`
	Message string         `json:"message"`
	Context map[string]any `json:"context,omitempty"`
}

// LogsToJSON marshals a log slice, tolerating nil.
func LogsToJSON(entries []LogEntry) string {
	if entries == nil {
		entries = []LogEntry{}
	}
	data, err := json.Marshal(entries)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// LogsFromJSON unmarshals a stored log column, returning an empty slice on
// malformed input.
func LogsFromJSON(raw string) []LogEntry {
	var entries []LogEntry
	if raw == "" || json.Unmarshal([]byte(raw), &entries) != nil || entries == nil {
		return []LogEntry{}
	}
	return entries
}

// Ability catalogue mirrored from the original Laravel application.
const (
	AbilityRunBackups            = "run-backups"
	AbilityDownloadSnapshots     = "download-snapshots"
	AbilityDeleteSnapshots       = "delete-snapshots"
	AbilityOperateRestores       = "operate-restores"
	AbilityUseAdminer            = "use-adminer"
	AbilityManageDatabaseServers = "manage-database-servers"
	AbilityManageVolumes         = "manage-volumes"
	AbilityManageAgents          = "manage-agents"
	AbilityManageBackupSettings  = "manage-backup-settings"
	AbilityManageNotifications   = "manage-notifications"
	AbilityManageUsers           = "manage-users"
)

// AbilityInfo describes one catalogue ability.
type AbilityInfo struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Group       string `json:"group"`
}

// Abilities lists every catalogue ability.
var Abilities = []AbilityInfo{
	{AbilityRunBackups, "Run backups", "Run backups on demand and cancel running backups.", "Operations"},
	{AbilityDownloadSnapshots, "Download snapshots", "Download snapshot files.", "Operations"},
	{AbilityDeleteSnapshots, "Delete snapshots", "Delete snapshots.", "Operations"},
	{AbilityOperateRestores, "Operate restores", "Restore from snapshots and cancel running restores.", "Operations"},
	{AbilityUseAdminer, "Use Adminer", "Open the built-in database browser.", "Operations"},
	{AbilityManageDatabaseServers, "Manage database servers", "Create, edit and delete database connections and their backup configuration.", "Configuration"},
	{AbilityManageVolumes, "Manage volumes", "Create, edit and delete storage volumes.", "Configuration"},
	{AbilityManageAgents, "Manage agents", "Create, edit, delete and regenerate tokens for remote agents.", "Configuration"},
	{AbilityManageBackupSettings, "Manage backup settings", "Configure backup schedules and global backup settings.", "Configuration"},
	{AbilityManageNotifications, "Manage notifications", "Create, edit, delete and test notification channels.", "Configuration"},
	{AbilityManageUsers, "Manage users", "Invite, edit and remove users in the organization.", "Configuration"},
}

// AllAbilityNames returns the sorted catalogue ability names.
func AllAbilityNames() []string {
	names := make([]string, 0, len(Abilities))
	for _, a := range Abilities {
		names = append(names, a.Name)
	}
	sort.Strings(names)
	return names
}

// ValidAbility reports whether name is in the code-defined ability catalogue.
func ValidAbility(name string) bool {
	for _, a := range Abilities {
		if a.Name == name {
			return true
		}
	}
	return false
}

// RoleOrder is the display order of the built-in roles.
var RoleOrder = []string{"admin", "member", "operator", "viewer"}

// Role is a global role definition and the abilities it grants.
type Role struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Label       string   `json:"label"`
	BuiltIn     bool     `json:"built_in"`
	Abilities   []string `json:"abilities"`
	MemberCount int      `json:"member_count"`
	CreatedAt   string   `json:"created_at,omitempty"`
	UpdatedAt   string   `json:"updated_at,omitempty"`
}

// Setting keys stored in the global settings table.
const (
	SettingAdminerEnabled     = "app.adminer_enabled"
	SettingJobTries           = "backup.job_tries"
	SettingJobTimeout         = "backup.job_timeout"
	SettingJobBackoff         = "backup.job_backoff"
	SettingVerifyFiles        = "backup.verify_files"
	SettingVerifyFilesCron    = "backup.verify_files_cron"
	SettingVerifyFilesLastRun = "backup.verify_files_last_run"
	SettingPostBackupScript   = "backup.post_backup_script"
	SettingPostRestoreScript  = "backup.post_restore_script"
)

// DefaultVerifyFilesCron is the schedule used when backup.verify_files_cron is
// not configured: daily at 05:00, matching the original application.
const DefaultVerifyFilesCron = "0 5 * * *"

// Defaults and accepted ranges for the global backup job settings, mirroring
// the original application.
const (
	DefaultJobTries          = 3
	DefaultJobTimeoutSeconds = 7200
	DefaultJobBackoffSeconds = 60
	MinJobTries              = 1
	MaxJobTries              = 10
	MinJobTimeoutSeconds     = 60
	MaxJobTimeoutSeconds     = 86400
	MinJobBackoffSeconds     = 0
	MaxJobBackoffSeconds     = 3600
)

// BackupSettings are the global job, verification and hook script settings
// editable from the Configuration screen. Hook scripts are global and only
// editable by super admins because they run as shell on the host.
type BackupSettings struct {
	JobTries          int    `json:"job_tries"`
	JobTimeout        int    `json:"job_timeout"`
	JobBackoff        int    `json:"job_backoff"`
	VerifyFiles       bool   `json:"verify_files"`
	VerifyFilesCron   string `json:"verify_files_cron"`
	PostBackupScript  string `json:"post_backup_script"`
	PostRestoreScript string `json:"post_restore_script"`
}

// MaxPostScriptLength is the maximum accepted length of a hook script,
// mirroring the original application's validation rule.
const MaxPostScriptLength = 10000

// DefaultBackupSettings returns the defaults used for settings without a
// stored row, mirroring the original application's defaults.
func DefaultBackupSettings() BackupSettings {
	return BackupSettings{
		JobTries:          DefaultJobTries,
		JobTimeout:        DefaultJobTimeoutSeconds,
		JobBackoff:        DefaultJobBackoffSeconds,
		VerifyFiles:       true,
		VerifyFilesCron:   DefaultVerifyFilesCron,
		PostBackupScript:  "",
		PostRestoreScript: "",
	}
}

// ApplicationSettings are the runtime application settings editable from the
// Configuration screen. Environment variables are read-only and reported
// separately.
type ApplicationSettings struct {
	AdminerEnabled bool `json:"adminer_enabled"`
}

// DefaultApplicationSettings returns the defaults used for settings without a
// stored row, mirroring the original application's defaults.
func DefaultApplicationSettings() ApplicationSettings {
	return ApplicationSettings{AdminerEnabled: true}
}

// Organization is a tenant workspace.
type Organization struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsDefault bool   `json:"is_default"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
}

// Membership ties a user to an organization with a role.
type Membership struct {
	OrganizationID   string `json:"organization_id"`
	OrganizationName string `json:"organization_name"`
	Role             string `json:"role"`
}

// User is an application account.
type User struct {
	ID              int64        `json:"id"`
	Name            string       `json:"name"`
	Email           string       `json:"email"`
	PasswordHash    string       `json:"-"`
	IsSuperAdmin    bool         `json:"is_super_admin"`
	Locale          string       `json:"locale"`
	EmailVerifiedAt string       `json:"email_verified_at"`
	CreatedAt       string       `json:"created_at"`
	UpdatedAt       string       `json:"updated_at"`
	Role            string       `json:"role,omitempty"`
	Organizations   []Membership `json:"organizations,omitempty"`
	Abilities       []string     `json:"abilities,omitempty"`
}

// Invitation is a pending request for a new account in one organization.
type Invitation struct {
	ID              string   `json:"id"`
	OrganizationID  string   `json:"organization_id"`
	Name            string   `json:"name"`
	Email           string   `json:"email"`
	Role            string   `json:"role"`
	Abilities       []string `json:"abilities"`
	IsSuperAdmin    bool     `json:"is_super_admin"`
	TokenHash       string   `json:"-"`
	ExpiresAt       string   `json:"expires_at"`
	AcceptedAt      string   `json:"accepted_at"`
	InvitedByUserID *int64   `json:"invited_by_user_id"`
	CreatedAt       string   `json:"created_at"`
	UpdatedAt       string   `json:"updated_at"`
	Status          string   `json:"status"`
}

// Agent is a remote backup runner registered in an organization.
type Agent struct {
	ID              string  `json:"id"`
	OrganizationID  string  `json:"organization_id"`
	Name            string  `json:"name"`
	TokenHash       string  `json:"-"`
	Version         string  `json:"version"`
	CommitHash      string  `json:"commit_hash"`
	LastHeartbeatAt *string `json:"last_heartbeat_at"`
	CreatedAt       string  `json:"created_at"`
	UpdatedAt       string  `json:"updated_at"`
	ServerCount     int     `json:"server_count"`
}

// Online reports whether the agent sent a heartbeat within the last minute.
func (a *Agent) Online() bool {
	if a.LastHeartbeatAt == nil {
		return false
	}
	t := ParseTime(*a.LastHeartbeatAt)
	return !t.IsZero() && time.Since(t) < time.Minute
}

// Status returns "online", "offline" or "never" for display.
func (a *Agent) Status() string {
	if a.Online() {
		return "online"
	}
	if a.LastHeartbeatAt != nil {
		return "offline"
	}
	return "never"
}

// MinorVersion returns the "major.minor" part of a semver string, or "".
func MinorVersion(version string) string {
	v := strings.TrimPrefix(strings.TrimSpace(version), "v")
	parts := strings.SplitN(v, ".", 3)
	if len(parts) < 3 || !allDigits(parts[0]) || !allDigits(parts[1]) {
		return ""
	}
	if parts[2] == "" || parts[2][0] < '0' || parts[2][0] > '9' {
		return ""
	}
	return parts[0] + "." + parts[1]
}

func allDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// VersionStatus compares the agent's reported version to the server's by
// major and minor only, mirroring v1: current, outdated, newer, legacy, dev,
// unknown or never.
func (a *Agent) VersionStatus(serverVersion string) string {
	if a.LastHeartbeatAt == nil {
		return "never"
	}
	if a.Version == "" {
		return "legacy"
	}
	agentMinor := MinorVersion(a.Version)
	if agentMinor == "" {
		return "dev"
	}
	serverMinor := MinorVersion(serverVersion)
	if serverMinor == "" {
		return "unknown"
	}
	agentParts := strings.Split(agentMinor, ".")
	serverParts := strings.Split(serverMinor, ".")
	aMajor, _ := strconv.Atoi(agentParts[0])
	aMinor, _ := strconv.Atoi(agentParts[1])
	sMajor, _ := strconv.Atoi(serverParts[0])
	sMinor, _ := strconv.Atoi(serverParts[1])
	switch {
	case aMajor < sMajor || (aMajor == sMajor && aMinor < sMinor):
		return "outdated"
	case aMajor > sMajor || (aMajor == sMajor && aMinor > sMinor):
		return "newer"
	default:
		return "current"
	}
}

// NeedsUpdate reports whether the agent is on an older or unversioned build.
func (a *Agent) NeedsUpdate(serverVersion string) bool {
	status := a.VersionStatus(serverVersion)
	return status == "outdated" || status == "legacy"
}

// VersionLabel is the short label shown for the agent's version.
func (a *Agent) VersionLabel(serverVersion string) string {
	switch a.VersionStatus(serverVersion) {
	case "never":
		return ""
	case "legacy":
		return "Outdated"
	case "dev":
		if a.CommitHash != "" {
			return shortCommit(a.CommitHash)
		}
		return "dev"
	default:
		return "v" + strings.TrimPrefix(a.Version, "v")
	}
}

func shortCommit(commit string) string {
	if len(commit) > 7 {
		return commit[:7]
	}
	return commit
}

// NotificationTrigger controls which job outcomes notify a server's channels.
type NotificationTrigger string

const (
	NotificationTriggerAll     NotificationTrigger = "all"
	NotificationTriggerSuccess NotificationTrigger = "success"
	NotificationTriggerFailure NotificationTrigger = "failure"
	NotificationTriggerNone    NotificationTrigger = "none"
)

// ValidNotificationTrigger reports whether value is a supported trigger.
func ValidNotificationTrigger(value string) bool {
	switch NotificationTrigger(value) {
	case NotificationTriggerAll, NotificationTriggerSuccess, NotificationTriggerFailure, NotificationTriggerNone:
		return true
	}
	return false
}

// ShouldNotifyOn reports whether the trigger fires for a success/failure event.
func (t NotificationTrigger) ShouldNotifyOn(event string) bool {
	switch t {
	case NotificationTriggerAll:
		return true
	case NotificationTriggerSuccess:
		return event == "success"
	case NotificationTriggerFailure:
		return event == "failure"
	default:
		return false
	}
}

// NotificationChannelSelection controls whether a server uses every channel
// in the organization or only the ones attached to it.
type NotificationChannelSelection string

const (
	NotificationChannelSelectionAll      NotificationChannelSelection = "all"
	NotificationChannelSelectionSelected NotificationChannelSelection = "selected"
)

// ValidNotificationChannelSelection reports whether value is supported.
func ValidNotificationChannelSelection(value string) bool {
	return value == string(NotificationChannelSelectionAll) || value == string(NotificationChannelSelectionSelected)
}

// NotificationChannelType enumerates supported notification channel types.
type NotificationChannelType string

const (
	NotificationTypeEmail          NotificationChannelType = "email"
	NotificationTypeSlack          NotificationChannelType = "slack"
	NotificationTypeDiscord        NotificationChannelType = "discord"
	NotificationTypeDiscordWebhook NotificationChannelType = "discord_webhook"
	NotificationTypeTelegram       NotificationChannelType = "telegram"
	NotificationTypePushover       NotificationChannelType = "pushover"
	NotificationTypeGotify         NotificationChannelType = "gotify"
	NotificationTypePushPlus       NotificationChannelType = "pushplus"
	NotificationTypeWebhook        NotificationChannelType = "webhook"
)

// NotificationChannelTypes lists every supported channel type in display order.
var NotificationChannelTypes = []NotificationChannelType{
	NotificationTypeEmail, NotificationTypeSlack, NotificationTypeDiscord, NotificationTypeDiscordWebhook,
	NotificationTypeTelegram, NotificationTypePushover, NotificationTypeGotify, NotificationTypePushPlus,
	NotificationTypeWebhook,
}

// ValidNotificationChannelType reports whether value is a supported type.
func ValidNotificationChannelType(value string) bool {
	for _, t := range NotificationChannelTypes {
		if string(t) == value {
			return true
		}
	}
	return false
}

// Label returns the display name of the channel type.
func (t NotificationChannelType) Label() string {
	switch t {
	case NotificationTypeEmail:
		return "Email"
	case NotificationTypeSlack:
		return "Slack"
	case NotificationTypeDiscord:
		return "Discord (Bot)"
	case NotificationTypeDiscordWebhook:
		return "Discord (Webhook)"
	case NotificationTypeTelegram:
		return "Telegram"
	case NotificationTypePushover:
		return "Pushover"
	case NotificationTypeGotify:
		return "Gotify"
	case NotificationTypePushPlus:
		return "PushPlus"
	case NotificationTypeWebhook:
		return "Webhook"
	default:
		return string(t)
	}
}

// SensitiveFields lists the config keys encrypted at rest and blanked in API
// responses for a channel type, mirroring the original application.
func (t NotificationChannelType) SensitiveFields() []string {
	switch t {
	case NotificationTypeSlack:
		return []string{"webhook_url"}
	case NotificationTypeDiscord:
		return []string{"token"}
	case NotificationTypeDiscordWebhook:
		return []string{"url"}
	case NotificationTypeTelegram:
		return []string{"bot_token"}
	case NotificationTypePushover:
		return []string{"token", "user_key"}
	case NotificationTypeGotify:
		return []string{"token"}
	case NotificationTypePushPlus:
		return []string{"token"}
	case NotificationTypeWebhook:
		return []string{"secret"}
	default:
		return nil
	}
}

// NotificationChannel is a configured delivery target in an organization.
type NotificationChannel struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	Name           string         `json:"name"`
	Type           string         `json:"type"`
	Config         map[string]any `json:"config"`
	Enabled        bool           `json:"enabled"`
	CreatedAt      string         `json:"created_at"`
	UpdatedAt      string         `json:"updated_at"`
}

// DatabaseServer is a registered database connection.
type DatabaseServer struct {
	ID                           string         `json:"id"`
	OrganizationID               string         `json:"organization_id"`
	Name                         string         `json:"name"`
	DatabaseType                 string         `json:"database_type"`
	Host                         string         `json:"host"`
	Port                         int            `json:"port"`
	Username                     string         `json:"username"`
	Password                     string         `json:"-"`
	HasPassword                  bool           `json:"has_password"`
	Description                  string         `json:"description"`
	BackupsEnabled               bool           `json:"backups_enabled"`
	AgentID                      *string        `json:"agent_id"`
	AgentName                    string         `json:"agent_name,omitempty"`
	ExtraConfig                  map[string]any `json:"extra_config"`
	SSHHost                      string         `json:"ssh_host,omitempty"`
	SSHPort                      int            `json:"ssh_port,omitempty"`
	SSHUsername                  string         `json:"ssh_username,omitempty"`
	SSHPassword                  string         `json:"-"`
	SSHPrivateKey                string         `json:"-"`
	HasSSHPassword               bool           `json:"has_ssh_password,omitempty"`
	HasSSHPrivateKey             bool           `json:"has_ssh_private_key,omitempty"`
	NotificationTrigger          string         `json:"notification_trigger"`
	NotificationChannelSelection string         `json:"notification_channel_selection"`
	NotificationChannelIDs       []string       `json:"notification_channel_ids"`
	CreatedAt                    string         `json:"created_at"`
	UpdatedAt                    string         `json:"updated_at"`

	// Computed fields for listings and details.
	Backup         *Backup   `json:"backup,omitempty"`
	LatestSnapshot *Snapshot `json:"latest_snapshot,omitempty"`
	SnapshotCount  int       `json:"snapshot_count"`
	BackupCount    int       `json:"backup_count"`
}

// SSHConfigured reports whether an SSH tunnel is configured for the server.
func (s *DatabaseServer) SSHConfigured() bool {
	return s.SSHHost != ""
}

// Volume is a storage destination for snapshot archives.
type Volume struct {
	ID             string         `json:"id"`
	OrganizationID string         `json:"organization_id"`
	Name           string         `json:"name"`
	Type           string         `json:"type"`
	Config         map[string]any `json:"config"`
	CreatedAt      string         `json:"created_at"`
	UpdatedAt      string         `json:"updated_at"`

	// Computed fields.
	UsedBytes     int64 `json:"used_bytes"`
	SnapshotCount int   `json:"snapshot_count"`
}

// Schedule is a cron-based backup schedule.
type Schedule struct {
	ID             string  `json:"id"`
	OrganizationID string  `json:"organization_id"`
	Name           string  `json:"name"`
	Expression     string  `json:"expression"`
	LastCheckedAt  *string `json:"last_checked_at"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
	BackupCount    int     `json:"backup_count"`
}

// Backup is one backup configuration belonging to a database server.
type Backup struct {
	ID                     string   `json:"id"`
	OrganizationID         string   `json:"organization_id"`
	DatabaseServerID       string   `json:"database_server_id"`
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
	CreatedAt              string   `json:"created_at"`
	UpdatedAt              string   `json:"updated_at"`

	Schedule *Schedule `json:"schedule,omitempty"`
	Volumes  []Volume  `json:"volumes"`
}

// VolumeIDs returns the ids of the attached volumes.
func (b *Backup) VolumeIDs() []string {
	ids := make([]string, 0, len(b.Volumes))
	for _, v := range b.Volumes {
		ids = append(ids, v.ID)
	}
	return ids
}

// SnapshotFile records a copy of a snapshot archive on a volume.
type SnapshotFile struct {
	ID             string  `json:"id"`
	SnapshotID     string  `json:"snapshot_id"`
	VolumeID       *string `json:"volume_id"`
	VolumeName     string  `json:"volume_name"`
	Status         string  `json:"status"`
	FileExists     bool    `json:"file_exists"`
	FileVerifiedAt *string `json:"file_verified_at"`
	Error          string  `json:"error"`
	CreatedAt      string  `json:"created_at"`
}

// Snapshot is a stored backup archive.
type Snapshot struct {
	ID                string         `json:"id"`
	OrganizationID    string         `json:"organization_id"`
	BackupJobID       *string        `json:"backup_job_id"`
	DatabaseServerID  *string        `json:"database_server_id"`
	BackupID          *string        `json:"backup_id"`
	DatabaseName      string         `json:"database_name"`
	DatabaseType      string         `json:"database_type"`
	Filename          string         `json:"filename"`
	FileSize          int64          `json:"file_size"`
	Checksum          string         `json:"checksum"`
	CompressionType   string         `json:"compression_type"`
	Method            string         `json:"method"`
	Comment           string         `json:"comment"`
	Locked            bool           `json:"locked"`
	Deleting          bool           `json:"deleting"`
	Metadata          map[string]any `json:"metadata"`
	TriggeredByUserID *int64         `json:"triggered_by_user_id"`
	StartedAt         string         `json:"started_at"`
	CreatedAt         string         `json:"created_at"`
	ServerName        string         `json:"server_name"`
	FileMissing       bool           `json:"file_missing"`
	Files             []SnapshotFile `json:"files"`
}

// HasExistingFile reports whether at least one completed copy of the snapshot
// is still marked as present on a volume.
func (s *Snapshot) HasExistingFile() bool {
	for _, f := range s.Files {
		if f.Status == "completed" && f.FileExists {
			return true
		}
	}
	return false
}

// Job is a backup, restore or discovery work item.
type Job struct {
	ID                string     `json:"id"`
	OrganizationID    string     `json:"organization_id"`
	DatabaseServerID  *string    `json:"database_server_id"`
	BackupID          *string    `json:"backup_id"`
	SnapshotID        string     `json:"snapshot_id"`
	Kind              string     `json:"kind"`
	Status            string     `json:"status"`
	TriggerSource     string     `json:"trigger_source"`
	DatabaseName      string     `json:"database_name"`
	Filename          string     `json:"filename"`
	FileSize          int64      `json:"file_size"`
	Checksum          string     `json:"checksum"`
	DurationMs        int64      `json:"duration_ms"`
	ErrorMessage      string     `json:"error_message"`
	Logs              string     `json:"-"`
	LogEntries        []LogEntry `json:"log_entries,omitempty"`
	AgentID           *string    `json:"agent_id"`
	Payload           string     `json:"-"`
	TriggeredByUserID *int64     `json:"triggered_by_user_id"`
	LeaseExpiresAt    *string    `json:"lease_expires_at"`
	NextAttemptAt     *string    `json:"next_attempt_at"`
	Attempts          int        `json:"attempts"`
	StartedAt         *string    `json:"started_at"`
	CompletedAt       *string    `json:"completed_at"`
	CreatedAt         string     `json:"created_at"`
	UpdatedAt         string     `json:"updated_at"`
	ServerName        string     `json:"server_name"`
	ServerType        string     `json:"server_type"`
}

// IsInProgress reports whether the job is pending or running.
func (j *Job) IsInProgress() bool {
	return j.Status == JobPending || j.Status == JobRunning
}

// JobPayload is stored in backup_jobs.payload for restore and discovery jobs.
type JobPayload struct {
	SnapshotID         string         `json:"snapshot_id,omitempty"`
	TargetServerID     string         `json:"target_server_id,omitempty"`
	TargetDatabaseName string         `json:"target_database_name,omitempty"`
	BackupID           string         `json:"backup_id,omitempty"`
	Options            RestoreOptions `json:"options,omitempty"`
}

// RestoreOptions are the per-restore advanced options, mirroring v1.
type RestoreOptions struct {
	ForceDatabase   bool   `json:"force_database,omitempty"`
	OwnerUser       string `json:"owner_user,omitempty"`
	ParallelRestore bool   `json:"parallel_restore,omitempty"`
}

// Normalize trims whitespace and drops values with no effect.
func (o RestoreOptions) Normalize() RestoreOptions {
	o.OwnerUser = strings.TrimSpace(o.OwnerUser)
	return o
}

// Restore is a restore history record linked to the backup job that ran it.
// Status, timing and error are read from the linked job so the two never drift.
type Restore struct {
	ID                   string         `json:"id"`
	OrganizationID       string         `json:"organization_id"`
	JobID                *string        `json:"job_id"`
	SnapshotID           *string        `json:"snapshot_id"`
	TargetServerID       *string        `json:"target_server_id"`
	TargetDatabase       string         `json:"target_database"`
	Options              RestoreOptions `json:"options"`
	TriggeredByUserID    *int64         `json:"triggered_by_user_id"`
	TriggeredByName      string         `json:"triggered_by_name"`
	Status               string         `json:"status"`
	DurationMs           int64          `json:"duration_ms"`
	ErrorMessage         string         `json:"error_message"`
	StartedAt            *string        `json:"started_at"`
	CompletedAt          *string        `json:"completed_at"`
	SnapshotDatabaseName string         `json:"snapshot_database_name"`
	SnapshotDatabaseType string         `json:"snapshot_database_type"`
	SnapshotFilename     string         `json:"snapshot_filename"`
	TargetServerName     string         `json:"target_server_name"`
	CreatedAt            string         `json:"created_at"`
	UpdatedAt            string         `json:"updated_at"`
}

// SanitizeFilenamePart turns an arbitrary name into a safe filename token.
func SanitizeFilenamePart(value string) string {
	var b strings.Builder
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	result := strings.Trim(b.String(), "-")
	if result == "" {
		return "database"
	}
	return result
}

// EscapeIdentifier validates and returns a database identifier that is safe to
// embed in SQL commands: letters, digits and underscores only.
func ValidIdentifier(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_') {
			return false
		}
	}
	return true
}

// URLUserInfo formats credentials for URI-based clients (MongoDB).
func URLUserInfo(username, password string) string {
	if username == "" && password == "" {
		return ""
	}
	if password == "" {
		return url.User(username).String() + "@"
	}
	return url.UserPassword(username, password).String() + "@"
}
