// Package config loads runtime configuration from environment variables.
//
// Only a handful of variables are needed: the data directory, listen address
// and app secret. Everything else (users, servers, schedules) lives in the
// SQLite database.
package config

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	// Version is the application version reported by the API and the agent.
	Version = "2.0.0"
	// DefaultAddr is the default HTTP listen address.
	DefaultAddr = ":2226"
)

// Config is the resolved runtime configuration.
type Config struct {
	Addr                string
	DataDir             string
	DBPath              string
	AppKey              string
	Workers             int
	Debug               bool
	AgentMode           bool
	AgentURL            string
	AgentToken          string
	BackupEncryptionKey string
}

// Load reads configuration from the environment. When DATABASEMENT_URL is
// set the process runs as a remote agent and needs no database at all.
func Load() (*Config, error) {
	dataDir := envOr("DATABASEMENT_DATA_DIR", "data")
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve data dir: %w", err)
	}

	workers := 2
	if raw := os.Getenv("DATABASEMENT_WORKERS"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 32 {
			return nil, fmt.Errorf("invalid DATABASEMENT_WORKERS: %q", raw)
		}
		workers = n
	}

	cfg := &Config{
		Addr:                envOr("DATABASEMENT_ADDR", DefaultAddr),
		DataDir:             absData,
		DBPath:              envOr("DATABASEMENT_DB_PATH", filepath.Join(absData, "databasement.db")),
		AppKey:              os.Getenv("DATABASEMENT_APP_KEY"),
		Workers:             workers,
		Debug:               os.Getenv("DATABASEMENT_DEBUG") == "true",
		AgentURL:            strings.TrimRight(os.Getenv("DATABASEMENT_URL"), "/"),
		AgentToken:          os.Getenv("DATABASEMENT_AGENT_TOKEN"),
		BackupEncryptionKey: os.Getenv("DATABASEMENT_BACKUP_ENCRYPTION_KEY"),
	}
	cfg.AgentMode = cfg.AgentURL != ""
	return cfg, nil
}

// ResolveBackupEncryptionKey returns the 7-Zip password for encrypted backups.
// Like v1, a dedicated key overrides the app key; a "base64:" prefix is decoded
// and hex-encoded to keep the password CLI-safe. With no dedicated key the raw
// app key is used as hex.
func ResolveBackupEncryptionKey(envValue string, appKey []byte) (string, error) {
	value := strings.TrimSpace(envValue)
	if value == "" {
		return hex.EncodeToString(appKey), nil
	}
	if strings.HasPrefix(value, "base64:") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(value, "base64:"))
		if err != nil || len(decoded) == 0 {
			return "", fmt.Errorf("DATABASEMENT_BACKUP_ENCRYPTION_KEY is not valid base64")
		}
		return hex.EncodeToString(decoded), nil
	}
	return value, nil
}

// EnsureDataDir creates the data directory if it does not exist.
func (c *Config) EnsureDataDir() error {
	if err := os.MkdirAll(c.DataDir, 0o750); err != nil {
		return fmt.Errorf("create data dir %s: %w", c.DataDir, err)
	}
	if err := os.MkdirAll(filepath.Dir(c.DBPath), 0o750); err != nil {
		return fmt.Errorf("create database dir: %w", err)
	}
	return nil
}

func envOr(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}
