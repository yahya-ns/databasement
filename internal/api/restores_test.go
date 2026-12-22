package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/model"
)

func setupSnapshot(t *testing.T, e *testEnv, admin *http.Client, name string) (srvID, snapID, dbPath, volID string) {
	t.Helper()
	volPath := filepath.Join(e.dir, "vol-"+name)
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volume := e.createVolume(admin, "Vol "+name, volPath)
	volID = fieldStr(volume, "id")
	dbPath = filepath.Join(e.dir, name+".db")
	createSQLiteDB(t, dbPath)
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload(name, dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID = fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	e.waitJob(admin, jobID, model.JobCompleted)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots?server_id="+srvID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snapID = fieldStr(fieldArr(t, decodeObj(t, raw), "snapshots")[0].(map[string]any), "id")
	return
}

func TestRestoreHistoryOptionsAndPreview(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")
	srvID, snapID, dbPath, volID := setupSnapshot(t, e, admin, "restore")

	// Create restore with options through the restores endpoint.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/restores", map[string]any{
		"snapshot_id":      snapID,
		"target_server_id": srvID,
		"schema_name":      dbPath,
		"options": map[string]any{
			"force_database":   true,
			"owner_user":       "alice",
			"parallel_restore": true,
		},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := decodeObj(t, raw)
	job := fieldObj(t, created, "job")
	restoreObj := fieldObj(t, created, "restore")
	restoreID := fieldStr(restoreObj, "id")
	options := fieldObj(t, restoreObj, "options")
	if options["force_database"] != true || options["owner_user"] != "alice" || options["parallel_restore"] != true {
		t.Fatalf("restore options not persisted: %v", options)
	}
	e.waitJob(admin, fieldStr(job, "id"), model.JobCompleted)

	// History list and detail expose the restore and linked job state.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/restores?status=completed&search=restore", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	list := fieldArr(t, decodeObj(t, raw), "restores")
	if len(list) != 1 {
		t.Fatalf("expected 1 restore, got %d: %s", len(list), raw)
	}
	row := list[0].(map[string]any)
	if fieldStr(row, "status") != model.JobCompleted || fieldStr(row, "target_database") != dbPath ||
		fieldStr(row, "target_server_name") != "restore" || fieldStr(row, "triggered_by_name") != "Admin" {
		t.Fatalf("unexpected restore row: %v", row)
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/restores/"+restoreID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "restore"), "id") != restoreID {
		t.Fatalf("restore detail id mismatch: %s", raw)
	}

	// A postgres snapshot on the volume for ownership/parallel preview.
	meta := `{"dump_format":"custom","dump_privileges":false}`
	_, err := e.st.DB().Exec(`INSERT INTO snapshots (id, organization_id, database_name, database_type, filename,
		file_size, compression_type, method, metadata, started_at, created_at)
		VALUES ('pg-snap', ?, 'appdb', 'postgres', 'appdb.dump.gz', 10, 'gzip', 'manual', ?, ?, ?)`,
		orgID, meta, model.Now(), model.Now())
	if err != nil {
		t.Fatalf("insert postgres snapshot: %v", err)
	}
	_, err = e.st.DB().Exec(`INSERT INTO snapshot_files (id, snapshot_id, volume_id, volume_name, status, file_exists, created_at)
		VALUES ('pg-file', 'pg-snap', ?, 'Vol restore', 'completed', 1, ?)`, volID, model.Now())
	if err != nil {
		t.Fatalf("insert snapshot file: %v", err)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", map[string]any{
		"name": "PG", "database_type": "postgres", "host": "localhost", "port": 5432,
		"username": "postgres", "password": "secret",
		"backup": map[string]any{
			"database_selection_mode": "all", "compression_type": "gzip", "compression_level": 6,
			"volume_ids": []string{volID},
		},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	pgID := fieldStr(fieldObj(t, decodeObj(t, raw), "server"), "id")

	st, raw, _ = e.do(admin, http.MethodGet,
		"/api/v1/restores/preview?snapshot_id=pg-snap&target_server_id="+pgID+
			"&force_database=true&owner_user=alice&parallel_restore=true", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	preview := fieldObj(t, decodeObj(t, raw), "preview")
	if preview["compatible"] != true || preview["can_owner_user"] != true || preview["can_parallel_restore"] != true {
		t.Fatalf("unexpected postgres preview: %v", preview)
	}
	statements := fieldArr(t, preview, "ownership_statements")
	if len(statements) != 2 {
		t.Fatalf("expected 2 ownership statements, got %v", statements)
	}
	if first, _ := statements[0].(string); !strings.Contains(first, "ALTER DATABASE") {
		t.Fatalf("unexpected ownership statement: %v", statements)
	}

	// Type mismatch makes the preview incompatible.
	st, raw, _ = e.do(admin, http.MethodGet,
		"/api/v1/restores/preview?snapshot_id="+snapID+"&target_server_id="+pgID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	mismatch := fieldObj(t, decodeObj(t, raw), "preview")
	if mismatch["compatible"] != false || len(fieldArr(t, mismatch, "errors")) == 0 {
		t.Fatalf("expected incompatible preview, got %v", mismatch)
	}
}

func TestRestoreCancelAndAuthorization(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")
	_, snapID, dbPath, volID := setupSnapshot(t, e, admin, "cancel")

	// An agent-backed target keeps the restore job pending.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/agents", map[string]any{"name": "Agent A"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	agentID := fieldStr(fieldObj(t, decodeObj(t, raw), "agent"), "id")
	_, err := e.st.DB().Exec(`INSERT INTO volumes (id, organization_id, name, type, config, created_at, updated_at)
		VALUES ('remote-vol', ?, 'Remote', 's3', '{}', ?, ?)`, orgID, model.Now(), model.Now())
	if err != nil {
		t.Fatalf("insert remote volume: %v", err)
	}
	_, err = e.st.DB().Exec(`INSERT INTO snapshot_files (id, snapshot_id, volume_id, volume_name, status, file_exists, created_at)
		VALUES ('remote-file', ?, 'remote-vol', 'Remote', 'completed', 1, ?)`, snapID, model.Now())
	if err != nil {
		t.Fatalf("insert remote snapshot file: %v", err)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload("Agent SQLite", dbPath, volID, agentID), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	agentSrvID := fieldStr(fieldObj(t, decodeObj(t, raw), "server"), "id")

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/restores", map[string]any{
		"snapshot_id": snapID, "target_server_id": agentSrvID, "target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := decodeObj(t, raw)
	restoreID := fieldStr(fieldObj(t, created, "restore"), "id")
	if fieldStr(fieldObj(t, created, "job"), "status") != model.JobPending {
		t.Fatalf("expected pending agent restore: %s", raw)
	}

	// Viewer can read history but cannot create or cancel restores.
	e.createUser(admin, map[string]any{
		"name": "Viewer", "email": "viewer@example.com", "role": "viewer",
		"password": "password123", "password_confirmation": "password123",
	})
	viewer, _ := e.login("viewer@example.com", "password123")
	st, raw, _ = e.do(viewer, http.MethodGet, "/api/v1/restores", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/restores/"+restoreID+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/restores", map[string]any{
		"snapshot_id": snapID, "target_server_id": agentSrvID,
	}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Admin cancels the pending restore; cancelling again is rejected.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/restores/"+restoreID+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "restore"), "status") != model.JobCancelled {
		t.Fatalf("restore not cancelled: %s", raw)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/restores/"+restoreID+"/cancel", nil, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
}
