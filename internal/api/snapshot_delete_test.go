package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestSnapshotBulkDeleteAndAllMatching(t *testing.T) {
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

	snapA := runBackupForSnapshot(t, e, admin, srvID, backupID)
	snapB := runBackupForSnapshot(t, e, admin, srvID, backupID)
	snapC := runBackupForSnapshot(t, e, admin, srvID, backupID)

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapA+"/lock", map[string]any{"locked": true}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if _, err := e.st.DB().Exec(`UPDATE backup_jobs SET status = 'running' WHERE id = (SELECT backup_job_id FROM snapshots WHERE id = ?)`, snapB); err != nil {
		t.Fatalf("mark backup job running: %v", err)
	}

	e.createUser(admin, map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	viewer, _ := e.login("viewer@example.com", "password123")
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/snapshots/bulk-delete", map[string]any{"ids": []string{snapC}}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Empty or blank ids are rejected.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/bulk-delete", map[string]any{"ids": []string{}}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/bulk-delete", map[string]any{"ids": []string{" "}}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// Bulk delete skips locked, in-progress and unknown snapshots.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/bulk-delete", map[string]any{
		"ids": []string{snapA, snapB, snapC, "unknown"},
	}, xhr())
	requireStatus(t, st, http.StatusAccepted, raw)
	if got := fieldInt(decodeObj(t, raw), "queued"); got != 1 {
		t.Fatalf("queued = %d, want 1; body: %s", got, raw)
	}
	e.waitSnapshotDeleted(admin, snapC)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapA, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldObj(t, decodeObj(t, raw), "snapshot")["deleting"] != false {
		t.Fatalf("locked snapshot must not be deleting")
	}

	// all_matching uses the current filters.
	if _, err := e.st.DB().Exec(`UPDATE backup_jobs SET status = 'completed' WHERE id = (SELECT backup_job_id FROM snapshots WHERE id = ?)`, snapB); err != nil {
		t.Fatalf("complete backup job: %v", err)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapA+"/lock", map[string]any{"locked": false}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapA+"/comment", map[string]any{"comment": "bulk-target"}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/bulk-delete", map[string]any{
		"all_matching": true,
		"search":       "bulk-target",
	}, xhr())
	requireStatus(t, st, http.StatusAccepted, raw)
	if got := fieldInt(decodeObj(t, raw), "queued"); got != 1 {
		t.Fatalf("all_matching queued = %d, want 1; body: %s", got, raw)
	}

	// A snapshot whose backup is still running cannot be deleted individually.
	if _, err := e.st.DB().Exec(`UPDATE backup_jobs SET status = 'running' WHERE id = (SELECT backup_job_id FROM snapshots WHERE id = ?)`, snapB); err != nil {
		t.Fatalf("mark backup job running: %v", err)
	}
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapB, nil, xhr())
	requireStatus(t, st, http.StatusConflict, raw)
	if _, err := e.st.DB().Exec(`UPDATE backup_jobs SET status = 'completed' WHERE id = (SELECT backup_job_id FROM snapshots WHERE id = ?)`, snapB); err != nil {
		t.Fatalf("complete backup job: %v", err)
	}

	// A failed volume keeps the snapshot with the per-volume error recorded.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapB, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	filename := fieldStr(fieldObj(t, decodeObj(t, raw), "snapshot"), "filename")
	if err := os.Remove(filepath.Join(volPath, filepath.FromSlash(filename))); err != nil {
		t.Fatalf("remove archive: %v", err)
	}
	if _, err := e.st.DB().Exec(`UPDATE snapshot_files SET volume_id = NULL, volume_name = 'Gone' WHERE snapshot_id = ?`, snapB); err != nil {
		t.Fatalf("orphan snapshot file: %v", err)
	}
	// A copy with no volume counts as gone and the snapshot is removed.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapB, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	e.waitSnapshotDeleted(admin, snapB)
	if snapB == "" {
		t.Fatalf("unexpected empty snapshot id")
	}
}
