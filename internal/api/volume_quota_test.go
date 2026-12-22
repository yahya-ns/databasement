package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/model"
)

func TestVolumeQuotaValidationAndPersistence(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	volPath := filepath.Join(e.dir, "quota-volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}

	invalidQuotas := []any{-1, 0, 12.5, "not-a-number"}
	for _, quota := range invalidQuotas {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
			"name": "Bad quota", "type": "local",
			"config": map[string]any{"path": volPath, "max_storage_bytes": quota},
		}, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// Invalid notify-only flag is rejected when a limit is set.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Bad notify", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_bytes": 1024, "max_storage_notify_only": "maybe"},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Notify-only without a limit is dropped.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "No limit", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_notify_only": true},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := fieldObj(t, decodeObj(t, raw), "volume")
	noLimitCfg := fieldObj(t, created, "config")
	if _, ok := noLimitCfg["max_storage_notify_only"]; ok {
		t.Fatalf("notify-only flag should be dropped without a limit: %v", noLimitCfg)
	}

	// Valid quota and notify-only flag persist and are returned by the API.
	limit := int64(10 * 1024 * 1024)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Capped", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_bytes": limit, "max_storage_notify_only": true},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volume := fieldObj(t, decodeObj(t, raw), "volume")
	volID := fieldStr(volume, "id")
	cfg := fieldObj(t, volume, "config")
	if fieldInt(cfg, "max_storage_bytes") != limit || cfg["max_storage_notify_only"] != true {
		t.Fatalf("quota not persisted: %v", cfg)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/volumes", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	volumes := fieldArr(t, decodeObj(t, raw), "volumes")
	found := false
	for _, item := range volumes {
		v := item.(map[string]any)
		if v["id"] == volID {
			found = true
			vc := fieldObj(t, v, "config")
			if fieldInt(vc, "max_storage_bytes") != limit || vc["max_storage_notify_only"] != true {
				t.Fatalf("quota missing from volume list: %v", vc)
			}
		}
	}
	if !found {
		t.Fatalf("created capped volume not listed")
	}

	// Invalid update is rejected without changing the stored quota.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, map[string]any{
		"name": "Capped", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_bytes": -5},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Updating without quota keys keeps the existing quota.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, map[string]any{
		"name": "Capped Renamed", "type": "local",
		"config": map[string]any{"path": volPath},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	updatedCfg := fieldObj(t, fieldObj(t, decodeObj(t, raw), "volume"), "config")
	if fieldInt(updatedCfg, "max_storage_bytes") != limit {
		t.Fatalf("quota should survive an update without quota keys: %v", updatedCfg)
	}

	// A null limit clears both keys.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, map[string]any{
		"name": "Capped Renamed", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_bytes": nil, "max_storage_notify_only": true},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	clearedCfg := fieldObj(t, fieldObj(t, decodeObj(t, raw), "volume"), "config")
	if _, ok := clearedCfg["max_storage_bytes"]; ok {
		t.Fatalf("max_storage_bytes should be cleared: %v", clearedCfg)
	}
	if _, ok := clearedCfg["max_storage_notify_only"]; ok {
		t.Fatalf("max_storage_notify_only should be cleared with the limit: %v", clearedCfg)
	}
}

func TestVolumeQuotaBlocksBackupAndNotifyOnlyWarns(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	volPath := filepath.Join(e.dir, "quota-enforce")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	dbPath := filepath.Join(e.dir, "quota.db")
	createSQLiteDB(t, dbPath)

	// A limit far below the compressed archive size blocks the upload.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Tiny", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_bytes": 10},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload("Quota SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")

	triggerBackup := func() map[string]any {
		t.Helper()
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
		requireStatus(t, st, http.StatusCreated, raw)
		return fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any)
	}

	blockedJob := triggerBackup()
	failedJob := e.waitJob(admin, fieldStr(blockedJob, "id"), model.JobFailed)
	if !strings.Contains(strings.ToLower(fieldStr(failedJob, "error_message")), "quota") {
		t.Fatalf("expected quota error message, got %v", failedJob["error_message"])
	}
	logs := fieldArr(t, failedJob, "log_entries")
	foundQuotaLog := false
	for _, item := range logs {
		msg := fieldStr(item.(map[string]any), "message")
		if strings.Contains(msg, "Storage limit reached") {
			foundQuotaLog = true
		}
	}
	if !foundQuotaLog {
		t.Fatalf("expected storage limit log entry: %v", logs)
	}
	entries, err := os.ReadDir(volPath)
	if err != nil {
		t.Fatalf("read volume dir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("blocked backup left files on volume: %v", entries)
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(fieldArr(t, decodeObj(t, raw), "snapshots")) != 0 {
		t.Fatalf("blocked backup should not record a snapshot: %s", raw)
	}

	// Raise the limit so the backup fits and completes.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, map[string]any{
		"name": "Tiny", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_bytes": 10 * 1024 * 1024},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	fittingJob := triggerBackup()
	e.waitJob(admin, fieldStr(fittingJob, "id"), model.JobCompleted)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/volumes", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	used := int64(0)
	for _, item := range fieldArr(t, decodeObj(t, raw), "volumes") {
		v := item.(map[string]any)
		if v["id"] == volID {
			used = fieldInt(v, "used_bytes")
		}
	}
	if used <= 0 {
		t.Fatalf("expected used_bytes to reflect the stored snapshot")
	}

	// A tiny limit in notify-only mode still uploads and logs a warning.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, map[string]any{
		"name": "Tiny", "type": "local",
		"config": map[string]any{"path": volPath, "max_storage_bytes": 10, "max_storage_notify_only": true},
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	notifyJob := triggerBackup()
	completed := e.waitJob(admin, fieldStr(notifyJob, "id"), model.JobCompleted)
	foundWarning := false
	for _, item := range fieldArr(t, completed, "log_entries") {
		entry := item.(map[string]any)
		if fieldStr(entry, "level") == "warning" && strings.Contains(fieldStr(entry, "message"), "Notify-only") {
			foundWarning = true
		}
	}
	if !foundWarning {
		t.Fatalf("expected notify-only warning in job logs: %v", completed["log_entries"])
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(fieldArr(t, decodeObj(t, raw), "snapshots")) != 2 {
		t.Fatalf("expected the notify-only backup to record a snapshot: %s", raw)
	}
}
