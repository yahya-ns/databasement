package api_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"databasement/internal/api"
	"databasement/internal/model"
	"databasement/internal/store"
)

func TestAgentVersionCompatibilityStatuses(t *testing.T) {
	e := newTestEnvWith(t, func(d *api.Deps) { d.Version = "2.5.0" })
	admin, _ := e.setupAdmin()

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/agents", map[string]any{"name": "Versioned"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := decodeObj(t, raw)
	agentID := fieldStr(fieldObj(t, created, "agent"), "id")
	token := fieldStr(created, "token")

	cases := []struct {
		name        string
		version     string
		commit      string
		wantVersion string
		wantCommit  string
		wantStatus  string
		wantLabel   string
		wantUpdate  bool
	}{
		{"current patch", "v2.5.9", "ABCDEF12345", "2.5.9", "abcdef12345", "current", "v2.5.9", false},
		{"older minor", "2.4.0", "", "2.4.0", "", "outdated", "v2.4.0", true},
		{"newer minor", "2.6.0", "not-a-sha", "2.6.0", "", "newer", "v2.6.0", false},
		{"untagged build", "weird", "1234567", "dev", "1234567", "dev", "1234567", false},
		{"legacy without version", "", "", "", "", "legacy", "Outdated", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hdr := bearer(token)
			if tc.version != "" {
				hdr["X-Databasement-Version"] = tc.version
			}
			if tc.commit != "" {
				hdr["X-Databasement-Commit"] = tc.commit
			}
			st, raw, _ := e.do(newJarClient(), http.MethodPost, "/api/v1/agent/heartbeat", map[string]any{}, hdr)
			requireStatus(t, st, http.StatusOK, raw)

			st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/agents", nil, nil)
			requireStatus(t, st, http.StatusOK, raw)
			var target map[string]any
			for _, item := range fieldArr(t, decodeObj(t, raw), "agents") {
				a := item.(map[string]any)
				if fieldStr(a, "id") == agentID {
					target = a
				}
			}
			if target == nil {
				t.Fatalf("agent missing from list: %s", raw)
			}
			if fieldStr(target, "version") != tc.wantVersion || fieldStr(target, "commit_hash") != tc.wantCommit {
				t.Fatalf("version/commit = %q/%q, want %q/%q", target["version"], target["commit_hash"], tc.wantVersion, tc.wantCommit)
			}
			if fieldStr(target, "version_status") != tc.wantStatus || fieldStr(target, "version_label") != tc.wantLabel || target["needs_update"] != tc.wantUpdate {
				t.Fatalf("version view = status:%v label:%v needs_update:%v, want %s/%s/%v",
					target["version_status"], target["version_label"], target["needs_update"], tc.wantStatus, tc.wantLabel, tc.wantUpdate)
			}
		})
	}
}

func TestAgentClaimJobTypesAndDiscoveredDatabases(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	volPath := filepath.Join(e.dir, "volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volID := fieldStr(e.createVolume(admin, "Local", volPath), "id")

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/agents", map[string]any{"name": "Discoverer"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := decodeObj(t, raw)
	agentID := fieldStr(fieldObj(t, created, "agent"), "id")
	token := fieldStr(created, "token")
	_ = agentID

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", map[string]any{
		"name": "Agent MySQL", "database_type": "mysql", "host": "10.0.0.5", "port": 3306,
		"username": "root", "password": "secret", "agent_id": agentID,
		"backup": map[string]any{
			"database_selection_mode": "all", "compression_type": "gzip", "compression_level": 6,
			"volume_ids": []string{volID},
		},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	discoverID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")

	// An agent that only advertises restore (or advertises nothing) never
	// receives the pending discovery job.
	for _, body := range []map[string]any{{"job_types": []string{"restore"}}, {"job_types": []string{}}} {
		st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", body, bearer(token))
		requireStatus(t, st, http.StatusOK, raw)
		if decodeObj(t, raw)["job"] != nil {
			t.Fatalf("unadvertised job types must not be claimed: %s", raw)
		}
	}
	// Legacy agents that send no job_types still receive backup and discover.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)
	claimed := fieldObj(t, decodeObj(t, raw), "job")
	if fieldStr(claimed, "id") != discoverID || fieldStr(claimed, "kind") != model.JobKindDiscover {
		t.Fatalf("legacy claim = %v, want discover %s", claimed, discoverID)
	}

	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+discoverID+"/discovered-databases",
		map[string]any{"databases": []string{"app_one", "app_two"}}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/jobs?kind=backup", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	names := []string{}
	for _, item := range fieldArr(t, decodeObj(t, raw), "jobs") {
		job := item.(map[string]any)
		if job["status"] == model.JobPending && job["agent_id"] == agentID {
			names = append(names, fieldStr(job, "database_name"))
		}
	}
	if strings.Join(names, ",") != "app_one,app_two" && strings.Join(names, ",") != "app_two,app_one" {
		t.Fatalf("discovery child jobs = %v, want app_one and app_two", names)
	}

	// Claim the first child backup, then verify discovered-databases rejects it.
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{"job_types": []string{"backup"}}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)
	backupJob := fieldObj(t, decodeObj(t, raw), "job")
	if fieldStr(backupJob, "kind") != model.JobKindBackup {
		t.Fatalf("expected backup job, got %v", backupJob)
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+fieldStr(backupJob, "id")+"/discovered-databases",
		map[string]any{"databases": []string{"x"}}, bearer(token))
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
}

func setVolumeType(t *testing.T, e *testEnv, volID, volType, volPath string) {
	t.Helper()
	cfg, _ := json.Marshal(map[string]any{"path": volPath})
	if _, err := e.st.DB().Exec(`UPDATE volumes SET type = ?, config = ? WHERE id = ?`, volType, string(cfg), volID); err != nil {
		t.Fatalf("update volume type: %v", err)
	}
}

func waitCleanupJob(t *testing.T, e *testEnv, orgID, snapID string) *model.Job {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		list, err := e.st.ListJobs(orgID, store.JobFilter{Kind: model.JobKindCleanup})
		if err != nil {
			t.Fatalf("list cleanup jobs: %v", err)
		}
		for i := range list {
			if list[i].Status == model.JobPending && list[i].SnapshotID == snapID {
				return &list[i]
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no pending cleanup job created for snapshot %s", snapID)
	return nil
}

func TestAgentCleanupJobFlow(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	volPath := filepath.Join(e.dir, "volume")
	if err := os.MkdirAll(volPath, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	volID := fieldStr(e.createVolume(admin, "Local", volPath), "id")
	dbPath := filepath.Join(e.dir, "sample.db")
	createSQLiteDB(t, dbPath)

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/agents", map[string]any{"name": "Cleaner"}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	created := decodeObj(t, raw)
	agent := fieldObj(t, created, "agent")
	agentID := fieldStr(agent, "id")
	orgID := fieldStr(agent, "organization_id")
	token := fieldStr(created, "token")

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", sqliteServerPayload("Remote SQLite", dbPath, volID, agentID), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srv := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srv, "id")
	backupID := fieldStr(fieldObj(t, srv, "backup"), "id")

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup", map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{"job_types": []string{"backup"}}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+jobID+"/ack", map[string]any{
		"duration_ms": 10,
		"backup_result": map[string]any{
			"filename": "sweep.db.gz", "file_size": 12, "checksum": "abc",
			"database_name": dbPath, "database_type": "sqlite", "compression_type": "gzip",
			"files": []map[string]any{{"volume_id": volID, "volume_name": "Local", "status": "completed"}},
		},
	}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snap := fieldArr(t, decodeObj(t, raw), "snapshots")[0].(map[string]any)
	snapID := fieldStr(snap, "id")
	fileID := fieldStr(fieldArr(t, snap, "files")[0].(map[string]any), "id")

	// The server cannot reach the volume; deletion is handed to the agent.
	setVolumeType(t, e, volID, "azure", volPath)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	cleanupJob := waitCleanupJob(t, e, orgID, snapID)
	stored, err := e.st.GetSnapshot(orgID, snapID)
	if err != nil || !stored.Deleting {
		t.Fatalf("snapshot must stay marked deleting while the agent cleans up: %+v err=%v", stored, err)
	}
	setVolumeType(t, e, volID, "local", volPath)

	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{"job_types": []string{"cleanup"}}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)
	claimed := fieldObj(t, decodeObj(t, raw), "job")
	if fieldStr(claimed, "id") != cleanupJob.ID || fieldStr(claimed, "kind") != model.JobKindCleanup {
		t.Fatalf("claimed cleanup job = %v, want %s", claimed, cleanupJob.ID)
	}
	wo := fieldObj(t, claimed, "work_order")
	order := fieldObj(t, wo, "cleanup")
	if fieldStr(order, "filename") != "sweep.db.gz" || len(fieldArr(t, order, "files")) != 1 {
		t.Fatalf("cleanup work order = %v", wo)
	}
	if fieldStr(fieldArr(t, order, "files")[0].(map[string]any), "id") != fileID {
		t.Fatalf("cleanup file id mismatch: %v", order)
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+fieldStr(claimed, "id")+"/ack",
		map[string]any{"files": []map[string]any{{"id": fileID}}, "duration_ms": 12}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID, nil, nil)
	requireStatus(t, st, http.StatusNotFound, raw)

	// Failure path: the reported error keeps the snapshot with the copy error.
	if _, err := e.st.DB().Exec(`INSERT INTO snapshots (id, organization_id, database_server_id, backup_id,
		database_name, database_type, filename, locked, started_at, created_at)
		VALUES ('snap-fail', ?, ?, ?, ?, 'sqlite', 'fail.db.gz', 0, ?, ?)`,
		orgID, srvID, backupID, dbPath, model.Now(), model.Now()); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	if _, err := e.st.DB().Exec(`INSERT INTO snapshot_files (id, snapshot_id, volume_id, volume_name, status, file_exists, error, created_at)
		VALUES ('file-fail', 'snap-fail', ?, 'Local', 'completed', 1, '', ?)`, volID, model.Now()); err != nil {
		t.Fatalf("insert snapshot file: %v", err)
	}
	setVolumeType(t, e, volID, "azure", volPath)
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/snap-fail", nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	failJob := waitCleanupJob(t, e, orgID, "snap-fail")
	setVolumeType(t, e, volID, "local", volPath)
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/claim", map[string]any{"job_types": []string{"cleanup"}}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)
	if fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id") != failJob.ID {
		t.Fatalf("expected to claim cleanup job %s: %s", failJob.ID, raw)
	}
	st, raw, _ = e.do(newJarClient(), http.MethodPost, "/api/v1/agent/jobs/"+failJob.ID+"/fail", map[string]any{
		"error_message": "permission denied",
		"files":         []map[string]any{{"id": "file-fail", "error": "permission denied"}},
	}, bearer(token))
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/snap-fail", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	kept := fieldObj(t, decodeObj(t, raw), "snapshot")
	if kept["deleting"] != false || !strings.Contains(fieldStr(fieldArr(t, kept, "files")[0].(map[string]any), "error"), "permission denied") {
		t.Fatalf("failed cleanup should keep snapshot with per-copy error: %v", kept)
	}
}
