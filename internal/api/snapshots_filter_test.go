package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"databasement/internal/model"
)

func runBackupForSnapshot(t *testing.T, e *testEnv, c *http.Client, serverID, backupID string) string {
	t.Helper()
	st, raw, _ := e.do(c, http.MethodPost, "/api/v1/servers/"+serverID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	job := e.waitJob(c, jobID, model.JobCompleted)
	snapID := fieldStr(job, "snapshot_id")
	if snapID == "" {
		t.Fatalf("completed backup job missing snapshot_id: %v", job)
	}
	return snapID
}

func listSnapshotIDs(t *testing.T, e *testEnv, c *http.Client, query string) []string {
	t.Helper()
	st, raw, _ := e.do(c, http.MethodGet, "/api/v1/snapshots"+query, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	ids := make([]string, 0, len(snaps))
	for _, item := range snaps {
		ids = append(ids, fieldStr(item.(map[string]any), "id"))
	}
	return ids
}

func requireSnapshotIDs(t *testing.T, got, want []string) {
	t.Helper()
	counts := map[string]int{}
	for _, id := range want {
		counts[id]++
	}
	for _, id := range got {
		counts[id]--
		if counts[id] < 0 {
			t.Fatalf("unexpected snapshot ids: got %v, want %v", got, want)
		}
	}
	for _, n := range counts {
		if n != 0 {
			t.Fatalf("missing snapshot ids: got %v, want %v", got, want)
		}
	}
}

func TestSnapshotListFileMissingAndSearchFilters(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()

	volPath := filepath.Join(e.dir, "volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volID := fieldStr(e.createVolume(admin, "Local", volPath), "id")

	dbPathA := filepath.Join(e.dir, "alpha.db")
	createSQLiteDB(t, dbPathA)
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload("Alpha SQLite", dbPathA, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srvA := fieldObj(t, decodeObj(t, raw), "server")
	srvAID := fieldStr(srvA, "id")
	backupAID := fieldStr(fieldObj(t, srvA, "backup"), "id")
	snapAID := runBackupForSnapshot(t, e, admin, srvAID, backupAID)

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapAID+"/comment", map[string]any{
		"comment": "Nightly payroll archive",
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)

	dbPathB := filepath.Join(e.dir, "beta.db")
	createSQLiteDB(t, dbPathB)
	payloadB := sqliteServerPayload("Beta SQLite", dbPathB, volID, "")
	payloadB["host"] = "db-host.internal"
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", payloadB, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srvB := fieldObj(t, decodeObj(t, raw), "server")
	srvBID := fieldStr(srvB, "id")
	backupBID := fieldStr(fieldObj(t, srvB, "backup"), "id")
	snapBID := runBackupForSnapshot(t, e, admin, srvBID, backupBID)

	// Before any file disappears both snapshots have files present.
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, ""), []string{snapAID, snapBID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?file_missing=true"), nil)
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?file_missing=false"), []string{snapAID, snapBID})

	// Delete one archive and verify: only that snapshot is flagged missing.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapAID, nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	filenameA := fieldStr(fieldObj(t, decodeObj(t, raw), "snapshot"), "filename")
	if err := os.Remove(filepath.Join(volPath, filepath.FromSlash(filenameA))); err != nil {
		t.Fatalf("remove archive: %v", err)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)

	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?file_missing=true"), []string{snapAID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?file_missing=false"), []string{snapBID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?file_missing=1"), []string{snapAID})

	// Search covers comment, snapshot id, server name, server host and database name.
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?search=payroll"), []string{snapAID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?search="+snapBID), []string{snapBID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?search=beta"), []string{snapBID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?search=db-host.internal"), []string{snapBID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?search=alpha.db"), []string{snapAID})

	// Filters combine and keep the existing server_id/search behavior.
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?search=nightly&file_missing=true"), []string{snapAID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?search=nightly&file_missing=false"), nil)
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?server_id="+srvBID+"&file_missing=false"), []string{snapBID})
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?server_id="+srvAID+"&file_missing=false"), nil)
	requireSnapshotIDs(t, listSnapshotIDs(t, e, admin, "?server_id="+srvAID+"&search=alpha&file_missing=true"), []string{snapAID})

	// Invalid boolean values are rejected like other validation errors.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots?file_missing=maybe", nil, nil)
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
}
