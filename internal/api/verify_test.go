package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"databasement/internal/model"
)

func TestVerifySnapshotFilesEndpoint(t *testing.T) {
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

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	e.waitJob(admin, jobID, model.JobCompleted)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d: %s", len(snaps), raw)
	}
	snap := snaps[0].(map[string]any)
	snapID := fieldStr(snap, "id")
	filename := fieldStr(snap, "filename")
	if snap["file_missing"] != false {
		t.Fatalf("fresh snapshot should not be missing: %v", snap)
	}

	e.createUser(admin, map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	viewer, _ := e.login("viewer@example.com", "password123")
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Verification with the stored file intact keeps it present.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result := fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "snapshots") != 1 || fieldInt(result, "files") != 1 ||
		fieldInt(result, "missing_files") != 0 || fieldInt(result, "newly_missing") != 0 {
		t.Fatalf("unexpected verify result for existing file: %v", result)
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	verified := fieldObj(t, decodeObj(t, raw), "snapshot")
	if verified["file_missing"] != false {
		t.Fatalf("snapshot should not be missing after verifying existing file: %v", verified)
	}
	files := fieldArr(t, verified, "files")
	file := files[0].(map[string]any)
	if file["file_verified_at"] == nil {
		t.Fatalf("file_verified_at should be set: %v", file)
	}

	// Remove the archive from the volume: verification marks it missing.
	storedPath := filepath.Join(volPath, filepath.FromSlash(filename))
	if err := os.Remove(storedPath); err != nil {
		t.Fatalf("remove stored archive %s: %v", storedPath, err)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result = fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "missing_files") != 1 || fieldInt(result, "newly_missing") != 1 {
		t.Fatalf("unexpected verify result after delete: %v", result)
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snap = fieldArr(t, decodeObj(t, raw), "snapshots")[0].(map[string]any)
	if snap["file_missing"] != true {
		t.Fatalf("snapshot list should flag the missing file: %v", snap)
	}
	file = fieldArr(t, snap, "files")[0].(map[string]any)
	if file["file_exists"] != false {
		t.Fatalf("snapshot file should be marked missing: %v", file)
	}

	// The dashboard's recent snapshots carry the same warning flag.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/dashboard", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	recent := fieldArr(t, decodeObj(t, raw), "recent_snapshots")
	if len(recent) != 1 || recent[0].(map[string]any)["file_missing"] != true {
		t.Fatalf("dashboard should flag the missing file: %v", recent)
	}

	// A second pass is not "newly" missing.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result = fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "missing_files") != 1 || fieldInt(result, "newly_missing") != 0 {
		t.Fatalf("newly missing should only count transitions: %v", result)
	}

	// Putting the file back clears the warning on the next pass.
	if err := os.WriteFile(storedPath, []byte("archive"), 0o600); err != nil {
		t.Fatalf("restore archive: %v", err)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result = fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "missing_files") != 0 || fieldInt(result, "newly_missing") != 0 {
		t.Fatalf("restored file should verify clean: %v", result)
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldObj(t, decodeObj(t, raw), "snapshot")["file_missing"] != false {
		t.Fatalf("restored file should clear the warning: %s", raw)
	}
}
