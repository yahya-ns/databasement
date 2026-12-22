package api_test

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/model"
)

func quotePOSIX(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func jobLogContains(t *testing.T, job map[string]any, level, fragment string) bool {
	t.Helper()
	for _, item := range fieldArr(t, job, "log_entries") {
		entry := item.(map[string]any)
		if entry["level"] == level && strings.Contains(fieldStr(entry, "message"), fragment) {
			return true
		}
	}
	return false
}

func backupSettingsWithScripts(backupScript, restoreScript string) map[string]any {
	return map[string]any{
		"job_tries":           3,
		"job_timeout":         7200,
		"job_backoff":         60,
		"verify_files":        true,
		"verify_files_cron":   "0 5 * * *",
		"post_backup_script":  backupScript,
		"post_restore_script": restoreScript,
	}
}

func TestPostScriptsRunOnSuccessfulBackupAndRestore(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not available on this host")
	}
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()

	volPath := filepath.Join(e.dir, "volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volID := fieldStr(e.createVolume(admin, "Local", volPath), "id")
	dbPath := filepath.Join(e.dir, "sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload("Local SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")

	marker := filepath.Join(e.dir, "hook-output.txt")
	markerArg := quotePOSIX(marker)
	backupScript := fmt.Sprintf(`
printf 'backup|%%s|%%s|%%s|%%s|%%s|%%s\n' "$BACKUP_SERVER_ID" "$BACKUP_SERVER_NAME" "$BACKUP_DATABASE_NAME" "$BACKUP_DATABASE_TYPE" "$BACKUP_FILE_SIZE" "$BACKUP_VOLUME_NAME" >> %s
printf 'backup-meta|%%s|%%s\n' "$BACKUP_FILENAME" "$BACKUP_CHECKSUM" >> %s
echo "from-post-backup-hook"
`, markerArg, markerArg)
	restoreScript := fmt.Sprintf(`
printf 'restore|%%s|%%s|%%s|%%s|%%s|%%s\n' "$RESTORE_SERVER_ID" "$RESTORE_SERVER_NAME" "$RESTORE_DATABASE_NAME" "$RESTORE_DATABASE_TYPE" "$RESTORE_SOURCE_DATABASE" "$RESTORE_VOLUME_NAME" >> %s
printf 'restore-file|%%s\n' "$RESTORE_SNAPSHOT_FILENAME" >> %s
echo "from-post-restore-hook"
`, markerArg, markerArg)

	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/settings/backup", backupSettingsWithScripts(backupScript, restoreScript), xhr())
	requireStatus(t, st, http.StatusOK, raw)

	// Backup runs the post-backup script and keeps its output in the job log.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	backupJob := e.waitJob(admin, jobID, model.JobCompleted)
	if !jobLogContains(t, backupJob, "info", "Running post backup script") ||
		!jobLogContains(t, backupJob, "info", "from-post-backup-hook") ||
		!jobLogContains(t, backupJob, "success", "Post backup script completed successfully") {
		t.Fatalf("post-backup script logs missing: %v", backupJob["log_entries"])
	}

	backupMarker, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read hook marker after backup: %v", err)
	}
	backupText := string(backupMarker)
	if !strings.Contains(backupText, "backup|"+srvID+"|Local SQLite|"+dbPath+"|sqlite|") ||
		!strings.Contains(backupText, "|Local\n") || !strings.Contains(backupText, "backup-meta|") {
		t.Fatalf("unexpected post-backup marker:\n%s", backupText)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snapshots := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snapshots) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(snapshots))
	}
	snap := snapshots[0].(map[string]any)
	snapID := fieldStr(snap, "id")

	// Restore runs the post-restore script with the restore variables.
	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJob := e.waitJob(admin, fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id"), model.JobCompleted)
	if !jobLogContains(t, restoreJob, "info", "Running post restore script") ||
		!jobLogContains(t, restoreJob, "info", "from-post-restore-hook") ||
		!jobLogContains(t, restoreJob, "success", "Post restore script completed successfully") {
		t.Fatalf("post-restore script logs missing: %v", restoreJob["log_entries"])
	}
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore did not bring back data: notes count=%d", got)
	}

	restoreMarker, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read hook marker after restore: %v", err)
	}
	restoreText := string(restoreMarker)
	if !strings.Contains(restoreText, "restore|"+srvID+"|Local SQLite|"+dbPath+"|sqlite|"+dbPath+"|Local\n") ||
		!strings.Contains(restoreText, "restore-file|"+fieldStr(snap, "filename")+"\n") {
		t.Fatalf("unexpected post-restore marker:\n%s", restoreText)
	}

	// A failing hook only logs a warning; the backup job still succeeds.
	failingScript := `echo "hook failure detail" >&2; exit 9`
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/settings/backup", backupSettingsWithScripts(failingScript, ""), xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	failingJobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	failingJob := e.waitJob(admin, failingJobID, model.JobCompleted)
	if !jobLogContains(t, failingJob, "info", "hook failure detail") ||
		!jobLogContains(t, failingJob, "warning", "Post backup script failed with a non-zero exit code") {
		t.Fatalf("failing hook warning missing: %v", failingJob["log_entries"])
	}
}
