package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"databasement/internal/engine"
	"databasement/internal/model"
)

func writeTestJSON(t *testing.T, w http.ResponseWriter, status int, value any) {
	t.Helper()
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		t.Errorf("encode response: %v", err)
	}
}

func discardLogger() *log.Logger {
	return log.New(io.Discard, "", 0)
}

func TestClientRequestsAndErrorMapping(t *testing.T) {
	var mu sync.Mutex
	var heartbeatBody map[string]string
	var heartbeatAuth, heartbeatVersion, heartbeatCommit string
	var heartbeatCalls int
	var gotAck AckPayload
	var gotAckID string
	var gotFail FailPayload
	var gotFailID string
	var gotJobHeartbeatID string
	var claimCalls int
	var claimJobTypes []string
	var claimVersion, claimCommit string

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agent/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		heartbeatCalls++
		heartbeatAuth = r.Header.Get("Authorization")
		heartbeatVersion = r.Header.Get("X-Databasement-Version")
		heartbeatCommit = r.Header.Get("X-Databasement-Commit")
		_ = json.NewDecoder(r.Body).Decode(&heartbeatBody)
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/claim", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		claimCalls++
		call := claimCalls
		var body struct {
			JobTypes []string `json:"job_types"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		claimJobTypes = body.JobTypes
		claimVersion = r.Header.Get("X-Databasement-Version")
		claimCommit = r.Header.Get("X-Databasement-Commit")
		mu.Unlock()
		if call == 1 {
			writeTestJSON(t, w, http.StatusOK, map[string]any{
				"job": map[string]any{
					"id":            "job-1",
					"kind":          model.JobKindDiscover,
					"lease_seconds": 90,
					"work_order": map[string]any{
						"job_id": "job-1",
						"kind":   model.JobKindDiscover,
						"server": map[string]any{"id": "srv-1", "name": "Local", "database_type": "sqlite"},
						"backup": map[string]any{"database_names": []string{"/data/app.db"}},
					},
				},
			})
			return
		}
		writeTestJSON(t, w, http.StatusOK, map[string]any{"job": nil})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotJobHeartbeatID = r.PathValue("id")
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotAckID = r.PathValue("id")
		err := json.NewDecoder(r.Body).Decode(&gotAck)
		mu.Unlock()
		if err != nil {
			t.Errorf("decode ack: %v", err)
		}
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/fail", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotFailID = r.PathValue("id")
		err := json.NewDecoder(r.Body).Decode(&gotFail)
		mu.Unlock()
		if err != nil {
			t.Errorf("decode fail: %v", err)
		}
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Trailing slash on the base URL is trimmed.
	client := NewClient(srv.URL+"/", "agent-token", "1.2.3", "deadbeef", discardLogger())
	client.HTTP = srv.Client()
	ctx := context.Background()

	if err := client.Heartbeat(ctx); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	mu.Lock()
	if heartbeatAuth != "Bearer agent-token" {
		t.Fatalf("Authorization = %q", heartbeatAuth)
	}
	if heartbeatVersion != "1.2.3" || heartbeatCommit != "deadbeef" {
		t.Fatalf("version headers = %q / %q", heartbeatVersion, heartbeatCommit)
	}
	if heartbeatBody["version"] != "1.2.3" || heartbeatBody["commit_hash"] != "deadbeef" {
		t.Fatalf("heartbeat body = %v", heartbeatBody)
	}
	mu.Unlock()

	job, err := client.Claim(ctx)
	if err != nil {
		t.Fatalf("Claim: %v", err)
	}
	if job == nil {
		t.Fatal("expected a claimed job")
	}
	if job.ID != "job-1" || job.Kind != model.JobKindDiscover || job.LeaseSeconds != 90 {
		t.Fatalf("unexpected claimed job: %+v", job)
	}
	if job.WorkOrder.Server.ID != "srv-1" || job.WorkOrder.Backup.DatabaseNames[0] != "/data/app.db" {
		t.Fatalf("unexpected work order: %+v", job.WorkOrder)
	}
	mu.Lock()
	if len(claimJobTypes) != 4 || claimJobTypes[0] != model.JobKindBackup || claimJobTypes[3] != model.JobKindCleanup {
		t.Fatalf("claim job_types = %v, want all four runner types", claimJobTypes)
	}
	if claimVersion != "1.2.3" || claimCommit != "deadbeef" {
		t.Fatalf("claim headers = %q / %q", claimVersion, claimCommit)
	}
	mu.Unlock()

	// Second claim returns nil when the queue is empty.
	job, err = client.Claim(ctx)
	if err != nil || job != nil {
		t.Fatalf("empty claim = (%+v, %v), want (nil, nil)", job, err)
	}

	if err := client.HeartbeatJob(ctx, "job-9"); err != nil {
		t.Fatalf("HeartbeatJob: %v", err)
	}
	mu.Lock()
	if gotJobHeartbeatID != "job-9" {
		t.Fatalf("heartbeat job id = %q", gotJobHeartbeatID)
	}
	mu.Unlock()

	ack := AckPayload{
		Logs:         []model.LogEntry{{Time: model.Now(), Level: "info", Message: "done"}},
		DurationMs:   123,
		BackupResult: &engine.BackupResult{Filename: "x.db.gz", FileSize: 10},
		Databases:    []string{"a", "b"},
	}
	if err := client.Ack(ctx, "job-1", ack); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	mu.Lock()
	if gotAckID != "job-1" || gotAck.DurationMs != 123 || len(gotAck.Logs) != 1 || gotAck.BackupResult == nil ||
		gotAck.BackupResult.Filename != "x.db.gz" || strings.Join(gotAck.Databases, ",") != "a,b" {
		t.Fatalf("unexpected ack payload: id=%q payload=%+v", gotAckID, gotAck)
	}
	mu.Unlock()

	fail := FailPayload{
		ErrorMessage: "disk full",
		Logs:         []model.LogEntry{{Time: model.Now(), Level: "error", Message: "disk full"}},
		DurationMs:   45,
	}
	if err := client.Fail(ctx, "job-2", fail); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	mu.Lock()
	if gotFailID != "job-2" || gotFail.ErrorMessage != "disk full" || gotFail.DurationMs != 45 || len(gotFail.Logs) != 1 {
		t.Fatalf("unexpected fail payload: id=%q payload=%+v", gotFailID, gotFail)
	}
	mu.Unlock()

	// Non-2xx responses map to APIError using message, then error, then raw.
	errorCases := []struct {
		name       string
		status     int
		body       string
		wantMsg    string
		wantErrStr string
	}{
		{name: "message field", status: http.StatusUnauthorized, body: `{"message":"Invalid agent token."}`, wantMsg: "Invalid agent token."},
		{name: "error field", status: http.StatusForbidden, body: `{"error":"Agent is disabled"}`, wantMsg: "Agent is disabled"},
		{name: "plain body", status: http.StatusInternalServerError, body: "boom\n", wantMsg: "boom"},
		{name: "empty body", status: http.StatusBadGateway, body: "", wantMsg: "", wantErrStr: "server returned HTTP 502"},
		{name: "bad json body", status: http.StatusConflict, body: "<html>", wantMsg: "<html>"},
	}
	for _, tc := range errorCases {
		t.Run(tc.name, func(t *testing.T) {
			errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer errSrv.Close()
			c := NewClient(errSrv.URL, "tok", "1", "c", discardLogger())
			c.HTTP = errSrv.Client()
			err := c.Heartbeat(context.Background())
			var apiErr *APIError
			if !errors.As(err, &apiErr) {
				t.Fatalf("expected *APIError, got %T (%v)", err, err)
			}
			if apiErr.StatusCode != tc.status {
				t.Fatalf("StatusCode = %d, want %d", apiErr.StatusCode, tc.status)
			}
			if apiErr.Message != tc.wantMsg {
				t.Fatalf("Message = %q, want %q", apiErr.Message, tc.wantMsg)
			}
			wantStr := tc.wantErrStr
			if wantStr == "" {
				wantStr = "server returned HTTP " + itoa(tc.status) + ": " + tc.wantMsg
			}
			if err.Error() != wantStr {
				t.Fatalf("Error() = %q, want %q", err.Error(), wantStr)
			}
		})
	}

	// A 2xx response with malformed JSON fails decoding.
	t.Run("invalid decode", func(t *testing.T) {
		badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "not-json")
		}))
		defer badSrv.Close()
		c := NewClient(badSrv.URL, "tok", "1", "c", discardLogger())
		c.HTTP = badSrv.Client()
		job, err := c.Claim(context.Background())
		if err == nil || job != nil {
			t.Fatalf("expected decode error, got job=%v err=%v", job, err)
		}
		if !strings.Contains(err.Error(), "decode response from /api/v1/agent/jobs/claim") {
			t.Fatalf("unexpected decode error: %v", err)
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			t.Fatalf("decode error should not be APIError: %v", err)
		}
	})
}

func itoa(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestRunJobReportsSuccessAndFailure(t *testing.T) {
	var mu sync.Mutex
	acks := map[string]AckPayload{}
	fails := map[string]FailPayload{}
	discovered := map[string][]string{}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/discovered-databases", func(w http.ResponseWriter, r *http.Request) {
		var payload struct {
			Databases []string `json:"databases"`
		}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode discovered databases: %v", err)
		}
		mu.Lock()
		discovered[r.PathValue("id")] = payload.Databases
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		var payload AckPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode ack: %v", err)
		}
		mu.Lock()
		acks[r.PathValue("id")] = payload
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/fail", func(w http.ResponseWriter, r *http.Request) {
		var payload FailPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode fail: %v", err)
		}
		mu.Lock()
		fails[r.PathValue("id")] = payload
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewClient(srv.URL, "tok", "1", "c", discardLogger())
	client.HTTP = srv.Client()
	// Keep lease heartbeats out of the way for fast jobs.
	client.HeartbeatInterval = time.Hour
	ctx := context.Background()

	// Discover success.
	client.RunJob(ctx, &ClaimedJob{
		ID:           "discover-1",
		Kind:         model.JobKindDiscover,
		LeaseSeconds: 90,
		WorkOrder: engine.WorkOrder{
			JobID:  "discover-1",
			Kind:   model.JobKindDiscover,
			Server: engine.ServerConfig{ID: "s1", Name: "SQLite", Type: "sqlite"},
			Backup: engine.BackupConfig{DatabaseNames: []string{"/data/a.db", "/data/b.db"}},
		},
	})
	mu.Lock()
	databases, ok := discovered["discover-1"]
	_, acked := acks["discover-1"]
	mu.Unlock()
	if !ok || acked {
		t.Fatalf("discover job must be reported via discovered-databases: ok=%v acked=%v", ok, acked)
	}
	if strings.Join(databases, ",") != "/data/a.db,/data/b.db" {
		t.Fatalf("discovered databases = %v", databases)
	}

	// Backup success using a real SQLite file and local volume.
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT); INSERT INTO notes (body) VALUES ('hi')`); err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
	_ = db.Close()
	volDir := filepath.Join(dir, "volume")
	if err := os.MkdirAll(volDir, 0o755); err != nil {
		t.Fatalf("mkdir volume: %v", err)
	}
	client.RunJob(ctx, &ClaimedJob{
		ID:           "backup-1",
		Kind:         model.JobKindBackup,
		LeaseSeconds: 90,
		WorkOrder: engine.WorkOrder{
			JobID:        "backup-1",
			Kind:         model.JobKindBackup,
			DatabaseName: dbPath,
			Server:       engine.ServerConfig{ID: "s1", Name: "Local SQLite", Type: "sqlite"},
			Backup:       engine.BackupConfig{CompressionType: "gzip", CompressionLevel: 6},
			Volumes: []engine.VolumeConfig{{
				ID: "v1", Name: "Local", Type: "local", Config: map[string]any{"path": volDir},
			}},
		},
	})
	mu.Lock()
	backupAck, ok := acks["backup-1"]
	_, failedInstead := fails["backup-1"]
	mu.Unlock()
	if failedInstead {
		t.Fatalf("backup job failed: %+v", fails["backup-1"])
	}
	if !ok || backupAck.BackupResult == nil {
		t.Fatal("backup job ack missing backup_result")
	}
	res := backupAck.BackupResult
	if res.Filename == "" || res.FileSize <= 0 || res.Checksum == "" || res.DatabaseType != "sqlite" {
		t.Fatalf("unexpected backup result: %+v", res)
	}
	if res.DatabaseName != dbPath {
		t.Fatalf("backup database name = %q, want %q", res.DatabaseName, dbPath)
	}
	if len(res.Files) != 1 || res.Files[0].Status != "completed" || res.Files[0].VolumeName != "Local" {
		t.Fatalf("unexpected backup transfers: %+v", res.Files)
	}
	entries, err := os.ReadDir(volDir)
	if err != nil {
		t.Fatalf("read volume dir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name() != res.Filename {
		t.Fatalf("volume contents = %v, want %q", entries, res.Filename)
	}
	if backupAck.DurationMs < 0 {
		t.Fatalf("negative duration: %d", backupAck.DurationMs)
	}
	foundSuccessLog := false
	for _, entry := range backupAck.Logs {
		if strings.Contains(entry.Message, "Backup completed successfully") || strings.Contains(entry.Message, "Transferred backup") {
			foundSuccessLog = true
		}
	}
	if !foundSuccessLog {
		t.Fatalf("expected progress logs in backup ack: %+v", backupAck.Logs)
	}

	// Cleanup success removes the file from its volume and reports per copy.
	if err := os.WriteFile(filepath.Join(volDir, "old-archive.db.gz"), []byte("old"), 0o600); err != nil {
		t.Fatalf("write cleanup file: %v", err)
	}
	client.RunJob(ctx, &ClaimedJob{
		ID:           "cleanup-1",
		Kind:         model.JobKindCleanup,
		LeaseSeconds: 90,
		WorkOrder: engine.WorkOrder{
			JobID: "cleanup-1",
			Kind:  model.JobKindCleanup,
			Cleanup: &engine.CleanupOrder{
				Filename: "old-archive.db.gz",
				Files: []engine.CleanupFile{{
					ID:     "file-1",
					Volume: engine.VolumeConfig{ID: "v1", Name: "Local", Type: "local", Config: map[string]any{"path": volDir}},
				}},
			},
		},
	})
	mu.Lock()
	cleanupAck, ok := acks["cleanup-1"]
	mu.Unlock()
	if !ok || len(cleanupAck.Files) != 1 || cleanupAck.Files[0].ID != "file-1" || cleanupAck.Files[0].Error != "" {
		t.Fatalf("cleanup ack = %+v (ok=%v)", cleanupAck.Files, ok)
	}
	if _, err := os.Stat(filepath.Join(volDir, "old-archive.db.gz")); !os.IsNotExist(err) {
		t.Fatalf("cleanup did not remove the file: %v", err)
	}

	// Cleanup partial failure reports the failed copy alongside the error.
	client.RunJob(ctx, &ClaimedJob{
		ID:           "cleanup-fail",
		Kind:         model.JobKindCleanup,
		LeaseSeconds: 90,
		WorkOrder: engine.WorkOrder{
			JobID: "cleanup-fail",
			Kind:  model.JobKindCleanup,
			Cleanup: &engine.CleanupOrder{
				Filename: "missing.db.gz",
				Files: []engine.CleanupFile{{
					ID:     "file-bad",
					Volume: engine.VolumeConfig{ID: "v2", Name: "Azure", Type: "azure", Config: map[string]any{}},
				}},
			},
		},
	})
	mu.Lock()
	cleanupFail, ok := fails["cleanup-fail"]
	_, cleanupAcked := acks["cleanup-fail"]
	mu.Unlock()
	if !ok || cleanupAcked {
		t.Fatalf("cleanup failure not reported: ok=%v acked=%v", ok, cleanupAcked)
	}
	if len(cleanupFail.Files) != 1 || cleanupFail.Files[0].ID != "file-bad" || cleanupFail.Files[0].Error == "" {
		t.Fatalf("cleanup fail files = %+v", cleanupFail.Files)
	}
	if !strings.Contains(cleanupFail.ErrorMessage, "could not delete") {
		t.Fatalf("cleanup fail message = %q", cleanupFail.ErrorMessage)
	}

	// Unknown job kind is reported to the fail endpoint.
	client.RunJob(ctx, &ClaimedJob{ID: "bogus-1", Kind: "bogus", LeaseSeconds: 90})
	mu.Lock()
	bogusFail, ok := fails["bogus-1"]
	_, bogusAcked := acks["bogus-1"]
	mu.Unlock()
	if !ok || bogusAcked {
		t.Fatalf("bogus job should fail only: fail=%v acked=%v", ok, bogusAcked)
	}
	if !strings.Contains(bogusFail.ErrorMessage, "unsupported job kind: bogus") {
		t.Fatalf("unexpected fail message: %q", bogusFail.ErrorMessage)
	}
	if len(bogusFail.Logs) == 0 || bogusFail.Logs[len(bogusFail.Logs)-1].Level != "error" {
		t.Fatalf("expected an error log entry: %+v", bogusFail.Logs)
	}

	// A backup with no volume fails during the engine step.
	client.RunJob(ctx, &ClaimedJob{
		ID:           "backup-no-vol",
		Kind:         model.JobKindBackup,
		LeaseSeconds: 90,
		WorkOrder: engine.WorkOrder{
			JobID:        "backup-no-vol",
			Kind:         model.JobKindBackup,
			DatabaseName: dbPath,
			Server:       engine.ServerConfig{ID: "s1", Name: "SQLite", Type: "sqlite"},
			Backup:       engine.BackupConfig{CompressionType: "gzip", CompressionLevel: 6},
		},
	})
	mu.Lock()
	noVolFail, ok := fails["backup-no-vol"]
	mu.Unlock()
	if !ok || !strings.Contains(noVolFail.ErrorMessage, "no storage volume") {
		t.Fatalf("expected no-volume failure, got %+v (ok=%v)", noVolFail, ok)
	}

	// Restore without a snapshot fails and is reported.
	client.RunJob(ctx, &ClaimedJob{
		ID:           "restore-bad",
		Kind:         model.JobKindRestore,
		LeaseSeconds: 90,
		WorkOrder:    engine.WorkOrder{JobID: "restore-bad", Kind: model.JobKindRestore},
	})
	mu.Lock()
	restoreFail, ok := fails["restore-bad"]
	mu.Unlock()
	if !ok || !strings.Contains(restoreFail.ErrorMessage, "no snapshot") {
		t.Fatalf("expected restore failure, got %+v (ok=%v)", restoreFail, ok)
	}
}

func TestRunJobDiscoveryFallsBackToAckOnOlderServer(t *testing.T) {
	var got AckPayload
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		var payload AckPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode ack: %v", err)
		}
		mu.Lock()
		got = payload
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewClient(srv.URL, "tok", "1", "c", discardLogger())
	client.HTTP = srv.Client()
	client.HeartbeatInterval = time.Hour
	client.RunJob(context.Background(), &ClaimedJob{
		ID:           "discover-legacy",
		Kind:         model.JobKindDiscover,
		LeaseSeconds: 90,
		WorkOrder: engine.WorkOrder{
			JobID:  "discover-legacy",
			Kind:   model.JobKindDiscover,
			Server: engine.ServerConfig{ID: "s1", Name: "SQLite", Type: "sqlite"},
			Backup: engine.BackupConfig{DatabaseNames: []string{"/data/old.db"}},
		},
	})
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(got.Databases, ",") != "/data/old.db" {
		t.Fatalf("fallback ack databases = %v", got.Databases)
	}
}

func TestRunJobStopsAndReportsWhenServerCancels(t *testing.T) {
	var mu sync.Mutex
	var failPayload FailPayload
	failed := make(chan struct{})
	var once sync.Once
	var heartbeatCalls int

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		heartbeatCalls++
		mu.Unlock()
		writeTestJSON(t, w, http.StatusConflict, map[string]string{"message": "Job is no longer active."})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/fail", func(w http.ResponseWriter, r *http.Request) {
		var payload FailPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode fail: %v", err)
		}
		mu.Lock()
		failPayload = payload
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
		once.Do(func() { close(failed) })
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewClient(srv.URL, "tok", "1", "c", discardLogger())
	client.HTTP = srv.Client()
	client.HeartbeatInterval = time.Hour
	client.runJobHook = func(ctx context.Context, _ *ClaimedJob, _ engine.Logger) (AckPayload, error) {
		<-ctx.Done()
		return AckPayload{}, ctx.Err()
	}

	done := make(chan struct{})
	go func() {
		client.RunJob(context.Background(), &ClaimedJob{ID: "cancel-1", Kind: model.JobKindBackup, LeaseSeconds: 1})
		close(done)
	}()
	select {
	case <-failed:
	case <-time.After(5 * time.Second):
		t.Fatal("agent did not stop and report a cancelled job after a 409 heartbeat")
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunJob did not return after cancellation")
	}
	mu.Lock()
	defer mu.Unlock()
	if heartbeatCalls == 0 {
		t.Fatal("expected at least one job heartbeat")
	}
	if !strings.Contains(failPayload.ErrorMessage, "cancelled") {
		t.Fatalf("fail message = %q, want cancellation notice", failPayload.ErrorMessage)
	}
}

func TestRunValidationAndAuthFailures(t *testing.T) {
	ctx := context.Background()

	if err := NewClient("", "tok", "1", "c", discardLogger()).Run(ctx); err == nil || !strings.Contains(err.Error(), "DATABASEMENT_URL") {
		t.Fatalf("missing URL error = %v", err)
	}
	if err := NewClient("http://example.invalid", "", "1", "c", discardLogger()).Run(ctx); err == nil || !strings.Contains(err.Error(), "DATABASEMENT_AGENT_TOKEN") {
		t.Fatalf("missing token error = %v", err)
	}

	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			mux := http.NewServeMux()
			mux.HandleFunc("POST /api/v1/agent/heartbeat", func(w http.ResponseWriter, r *http.Request) {
				writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
			})
			mux.HandleFunc("POST /api/v1/agent/jobs/claim", func(w http.ResponseWriter, r *http.Request) {
				writeTestJSON(t, w, status, map[string]string{"message": "agent token rejected"})
			})
			srv := httptest.NewServer(mux)
			defer srv.Close()
			client := NewClient(srv.URL, "bad-token", "1", "c", discardLogger())
			client.HTTP = srv.Client()
			client.HeartbeatInterval = time.Hour
			client.PollInterval = time.Millisecond

			err := client.Run(ctx)
			if err == nil || !strings.Contains(err.Error(), "agent authentication failed") {
				t.Fatalf("Run error = %v, want authentication failure", err)
			}
			var apiErr *APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != status {
				t.Fatalf("expected wrapped APIError with status %d, got %v", status, err)
			}
		})
	}
}

func TestRunProcessesClaimsUntilCancelled(t *testing.T) {
	var mu sync.Mutex
	var claimCalls, heartbeatCalls int
	var gotAck AckPayload
	acked := make(chan struct{})
	var once sync.Once

	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/agent/heartbeat", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		heartbeatCalls++
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/claim", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		claimCalls++
		call := claimCalls
		mu.Unlock()
		if call == 1 {
			writeTestJSON(t, w, http.StatusOK, map[string]any{
				"job": map[string]any{
					"id":            "run-job-1",
					"kind":          model.JobKindDiscover,
					"lease_seconds": 90,
					"work_order": map[string]any{
						"job_id": "run-job-1",
						"kind":   model.JobKindDiscover,
						"server": map[string]any{"id": "s1", "name": "SQLite", "database_type": "sqlite"},
						"backup": map[string]any{"database_names": []string{"/data/one.db"}},
					},
				},
			})
			return
		}
		writeTestJSON(t, w, http.StatusOK, map[string]any{"job": nil})
	})
	mux.HandleFunc("POST /api/v1/agent/jobs/{id}/ack", func(w http.ResponseWriter, r *http.Request) {
		var payload AckPayload
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Errorf("decode ack: %v", err)
		}
		mu.Lock()
		gotAck = payload
		mu.Unlock()
		writeTestJSON(t, w, http.StatusOK, map[string]bool{"ok": true})
		once.Do(func() { close(acked) })
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := NewClient(srv.URL, "tok", "1", "c", discardLogger())
	client.HTTP = srv.Client()
	client.PollInterval = 5 * time.Millisecond
	client.HeartbeatInterval = time.Hour

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx) }()

	select {
	case <-acked:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("timed out waiting for the agent to acknowledge the claimed job")
	}

	// Let the loop poll empty at least once, then stop it.
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		calls := claimCalls
		mu.Unlock()
		if calls >= 2 {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("agent did not poll again after finishing the job (claims=%d)", calls)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned error after cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after context cancellation")
	}

	mu.Lock()
	defer mu.Unlock()
	if strings.Join(gotAck.Databases, ",") != "/data/one.db" {
		t.Fatalf("acked databases = %v", gotAck.Databases)
	}
	if heartbeatCalls < 1 {
		t.Fatalf("expected at least one heartbeat, got %d", heartbeatCalls)
	}
}
