// Package engine implements the database dump/restore workflow: connect,
// dump, compress, upload, download, decompress and restore. It is shared by
// the embedded worker, the HTTP API (connection tests, discovery) and the
// standalone agent.
package engine

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"databasement/internal/model"
)

// SSHConfig configures an optional SSH tunnel to reach a private database.
type SSHConfig struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	Password   string `json:"password,omitempty"`
	PrivateKey string `json:"private_key,omitempty"`
}

// ServerConfig is the runtime view of a database server (secrets decrypted).
type ServerConfig struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Type     string         `json:"database_type"`
	Host     string         `json:"host"`
	Port     int            `json:"port"`
	Username string         `json:"username"`
	Password string         `json:"password"`
	Extra    map[string]any `json:"extra_config"`
	SSH      *SSHConfig     `json:"ssh,omitempty"`
}

// ExtraString returns a string value from extra_config.
func (s ServerConfig) ExtraString(key string) string {
	if s.Extra == nil {
		return ""
	}
	if v, ok := s.Extra[key].(string); ok {
		return v
	}
	return ""
}

// ExtraBool returns a boolean value from extra_config.
func (s ServerConfig) ExtraBool(key string) bool {
	if s.Extra == nil {
		return false
	}
	switch v := s.Extra[key].(type) {
	case bool:
		return v
	case string:
		return v == "true" || v == "1"
	case float64:
		return v != 0
	}
	return false
}

// ExtraStringSlice returns a string slice from extra_config.
func (s ServerConfig) ExtraStringSlice(key string) []string {
	if s.Extra == nil {
		return nil
	}
	switch v := s.Extra[key].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out
	case string:
		var out []string
		for _, part := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '\n' || r == '\r' }) {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
		return out
	}
	return nil
}

// PortOr returns the configured port or the fallback.
func (s ServerConfig) PortOr(fallback int) int {
	if s.Port > 0 {
		return s.Port
	}
	return fallback
}

// BackupConfig is the runtime view of a backup configuration.
type BackupConfig struct {
	ID                     string   `json:"id"`
	Path                   string   `json:"path"`
	CompressionType        string   `json:"compression_type"`
	CompressionLevel       int      `json:"compression_level"`
	EncryptionKey          string   `json:"encryption_key,omitempty"`
	ExcludedTables         []string `json:"excluded_tables"`
	DatabaseSelectionMode  string   `json:"database_selection_mode"`
	DatabaseNames          []string `json:"database_names"`
	DatabaseIncludePattern string   `json:"database_include_pattern"`
}

// VolumeConfig is the runtime view of a storage volume (secrets decrypted).
// UsedBytes is the volume's current snapshot usage when the work order is
// built. Nil means usage is unknown, in which case storage quotas are skipped.
type VolumeConfig struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Type      string         `json:"type"`
	Config    map[string]any `json:"config"`
	UsedBytes *int64         `json:"used_bytes,omitempty"`
}

// String reads a string field from the volume config.
func (v VolumeConfig) String(key string) string {
	if v.Config == nil {
		return ""
	}
	str, _ := v.Config[key].(string)
	return str
}

// StringOrNumber reads a string or number field from the volume config.
// This handles both string and numeric types (JSON decodes numbers as float64).
func (v VolumeConfig) StringOrNumber(key string) (string, error) {
	if v.Config == nil {
		return "", nil
	}
	raw, ok := v.Config[key]
	if !ok || raw == nil {
		return "", nil
	}
	switch value := raw.(type) {
	case string:
		return value, nil
	case float64:
		if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) {
			return "", fmt.Errorf("field %q must be an integer", key)
		}
		return strconv.FormatFloat(value, 'f', 0, 64), nil
	case int:
		return strconv.Itoa(value), nil
	case int64:
		return strconv.FormatInt(value, 10), nil
	default:
		return "", fmt.Errorf("field %q must be a string or number", key)
	}
}

// SnapshotRef describes a stored archive to download during restore.
type SnapshotRef struct {
	Filename        string       `json:"filename"`
	CompressionType string       `json:"compression_type"`
	EncryptionKey   string       `json:"encryption_key,omitempty"`
	DatabaseType    string       `json:"database_type"`
	DatabaseName    string       `json:"database_name"`
	DumpFormat      string       `json:"dump_format,omitempty"`
	DumpPrivileges  bool         `json:"dump_privileges,omitempty"`
	Volume          VolumeConfig `json:"volume"`
}

// CleanupFile is one stored copy to remove in a cleanup work order.
type CleanupFile struct {
	ID     string       `json:"id"`
	Volume VolumeConfig `json:"volume"`
}

// CleanupOrder lists the copies of one archive to delete.
type CleanupOrder struct {
	Filename   string        `json:"filename"`
	ServerName string        `json:"server_name"`
	Files      []CleanupFile `json:"files"`
}

// CleanupFileResult reports the outcome for one copy.
type CleanupFileResult struct {
	ID    string `json:"id"`
	Error string `json:"error,omitempty"`
}

// WorkOrder is the self-contained description of a job. Local workers build it
// from the database; the agent API sends it to agents at claim time.
type WorkOrder struct {
	JobID              string               `json:"job_id"`
	Kind               string               `json:"kind"`
	DatabaseName       string               `json:"database_name"`
	Server             ServerConfig         `json:"server"`
	Backup             BackupConfig         `json:"backup"`
	Volumes            []VolumeConfig       `json:"volumes"`
	BackupID           string               `json:"backup_id,omitempty"`
	Snapshot           *SnapshotRef         `json:"snapshot,omitempty"`
	TargetDatabaseName string               `json:"target_database_name,omitempty"`
	TargetServer       *ServerConfig        `json:"target_server,omitempty"`
	RestoreOptions     model.RestoreOptions `json:"restore_options,omitempty"`
	PostBackupScript   string               `json:"post_backup_script,omitempty"`
	PostRestoreScript  string               `json:"post_restore_script,omitempty"`
	Cleanup            *CleanupOrder        `json:"cleanup,omitempty"`
}

// VolumeTransfer records the upload result for one volume.
type VolumeTransfer struct {
	VolumeID   string `json:"volume_id"`
	VolumeName string `json:"volume_name"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
}

// BackupResult is returned by Backup.
type BackupResult struct {
	Filename        string           `json:"filename"`
	FileSize        int64            `json:"file_size"`
	Checksum        string           `json:"checksum"`
	DatabaseName    string           `json:"database_name"`
	DatabaseType    string           `json:"database_type"`
	CompressionType string           `json:"compression_type"`
	DumpFormat      string           `json:"dump_format,omitempty"`
	StartedAt       string           `json:"started_at"`
	DurationMs      int64            `json:"duration_ms"`
	Metadata        map[string]any   `json:"metadata,omitempty"`
	Files           []VolumeTransfer `json:"files"`
}

// DiscoverResult is returned when listing databases.
type DiscoverResult struct {
	Databases []string `json:"databases"`
}

// TestResult reports the outcome of a connection test.
type TestResult struct {
	Success    bool              `json:"success"`
	Message    string            `json:"message"`
	Details    map[string]string `json:"details,omitempty"`
	DurationMs int64             `json:"duration_ms"`
}

// Logger receives structured job log lines.
type Logger interface {
	Log(level, message string)
}

// FuncLogger adapts a function to Logger.
type FuncLogger func(level, message string)

// Log implements Logger.
func (f FuncLogger) Log(level, message string) {
	if f != nil {
		f(level, message)
	}
}

type nopLogger struct{}

func (nopLogger) Log(string, string) {}

func loggerOrNop(log Logger) Logger {
	if log == nil {
		return nopLogger{}
	}
	return log
}

func logf(log Logger, level, format string, args ...any) {
	log.Log(level, fmt.Sprintf(format, args...))
}

func compressionOrDefault(value string) model.CompressionType {
	if model.ValidCompressionType(value) {
		return model.CompressionType(value)
	}
	return model.CompressionGzip
}

func normalizeLevel(kind model.CompressionType, level int) int {
	if level <= 0 {
		level = 6
	}
	if max := kind.MaxLevel(); level > max {
		level = max
	}
	return level
}

// isSQLite returns true for the path-based SQLite type.
func isSQLite(value string) bool { return value == string(model.DatabaseSQLite) }
