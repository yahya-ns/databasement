package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/model"
	"databasement/internal/testutil"
)

func TestRemoteSQLiteOverSFTP(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	const secret = "remote-sqlite-ssh-secret"
	root := t.TempDir()
	srv := testutil.StartSFTPServer(t, root, "sqlite", secret)
	dbPath := filepath.Join(root, "app.db")
	createSQLiteDB(t, dbPath)
	remotePath := testutil.SFTPPathForLocal(dbPath)

	volumeDir := filepath.Join(e.dir, "volume")
	if err := os.MkdirAll(volumeDir, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volID := fieldStr(e.createVolume(admin, "Local", volumeDir), "id")

	payload := sqliteServerPayload("Remote SQLite", remotePath, volID, "")
	payload["ssh"] = map[string]any{
		"host": srv.Host, "port": srv.Port, "username": "sqlite", "password": secret,
	}
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/servers", payload, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("server response leaked SSH password: %s", raw)
	}
	srvInfo := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srvInfo, "id")
	backupID := fieldStr(fieldObj(t, srvInfo, "backup"), "id")

	// Connection test probes the remote SQLite file over SFTP.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("remote SQLite connection test failed: %s", raw)
	}

	// Backup downloads the remote database and stores the archive locally.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup",
		map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	e.waitJob(admin, jobID, model.JobCompleted)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d: %s", len(snaps), raw)
	}
	snapID := fieldStr(snaps[0].(map[string]any), "id")

	// Destroy remote data, then restore it over SFTP.
	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": remotePath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJobID := fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id")
	e.waitJob(admin, restoreJobID, model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("remote SQLite restore did not restore data: count=%d", got)
	}
}
