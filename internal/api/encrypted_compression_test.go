package api_test

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/model"
)

func sevenZipAvailable() bool {
	if v := strings.TrimSpace(os.Getenv("DATABASEMENT_7Z")); v != "" {
		if info, err := os.Stat(v); err == nil && !info.IsDir() {
			return true
		}
	}
	for _, name := range []string{"7z", "7zz", "7za"} {
		if _, err := exec.LookPath(name); err == nil {
			return true
		}
	}
	return false
}

func TestEncryptedCompressionValidationAndBackup(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	volPath := filepath.Join(e.dir, "encrypted-volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatal(err)
	}
	volID := fieldStr(e.createVolume(admin, "Local", volPath), "id")
	dbPath := filepath.Join(e.dir, "encrypted.db")
	createSQLiteDB(t, dbPath)

	payload := sqliteServerPayload("Encrypted SQLite", dbPath, volID, "")
	backupInput := payload["backup"].(map[string]any)
	backupInput["compression_type"] = "encrypted"
	backupInput["compression_level"] = 9
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/servers", payload, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), "test-encryption-key") {
		t.Fatalf("server response leaked encryption key: %s", raw)
	}
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backup := fieldObj(t, srv, "backup")
	backupID := fieldStr(backup, "id")
	if backup["compression_type"] != "encrypted" || fieldInt(backup, "compression_level") != 9 {
		t.Fatalf("encrypted compression not persisted: %v", backup)
	}
	if _, leaked := backup["encryption_key"]; leaked {
		t.Fatalf("backup response must not expose encryption_key: %v", backup)
	}

	// Encrypted max level is 9; higher levels and unknown types are rejected.
	badLevel := sqliteServerPayload("Bad level", dbPath, volID, "")
	badBackup := badLevel["backup"].(map[string]any)
	badBackup["compression_type"] = "encrypted"
	badBackup["compression_level"] = 10
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", badLevel, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	badType := sqliteServerPayload("Bad type", dbPath, volID, "")
	badType["backup"].(map[string]any)["compression_type"] = "brotli"
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", badType, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	if !sevenZipAvailable() {
		t.Skip("7-Zip binary not available for encrypted backup round-trip")
	}

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	job := e.waitJob(admin, jobID, model.JobCompleted)
	if strings.Contains(string(raw), "test-encryption-key") {
		t.Fatalf("backup response leaked encryption key: %s", raw)
	}
	if logsJSON, _ := json.Marshal(job["log_entries"]); strings.Contains(string(logsJSON), "test-encryption-key") {
		t.Fatalf("job logs leaked encryption key: %s", logsJSON)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snaps))
	}
	snap := snaps[0].(map[string]any)
	snapID := fieldStr(snap, "id")
	if snap["compression_type"] != "encrypted" || !strings.HasSuffix(fieldStr(snap, "filename"), ".7z") {
		t.Fatalf("snapshot not recorded as encrypted 7z: %v", snap)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(raw) < 6 || raw[0] != 0x37 || raw[1] != 0x7a || raw[2] != 0xbc || raw[3] != 0xaf || raw[4] != 0x27 || raw[5] != 0x1c {
		t.Fatalf("download is not a 7z archive")
	}

	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJob := fieldObj(t, decodeObj(t, raw), "job")
	e.waitJob(admin, fieldStr(restoreJob, "id"), model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore did not bring back data: notes count=%d", got)
	}
}
