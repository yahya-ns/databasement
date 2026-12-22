package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"databasement/internal/model"
)

func TestDispatchSnapshotDeletionSkipsLockedAndInProgress(t *testing.T) {
	fixture := newVerifyFixture(t)
	writeStoredFile(t, fixture)
	st := fixture.st

	if _, err := st.DB().Exec(`INSERT INTO snapshots (id, organization_id, database_server_id, backup_id,
		database_name, database_type, filename, locked, started_at, created_at) VALUES ('snap-locked', ?, NULL, NULL,
		'/data/app.db', 'sqlite', 'archive.db.gz', 1, ?, ?)`, fixture.orgID, model.Now(), model.Now()); err != nil {
		t.Fatalf("insert locked snapshot: %v", err)
	}
	if _, err := st.DB().Exec(`INSERT INTO backup_jobs (id, organization_id, kind, status, created_at, updated_at)
		VALUES ('job-running', ?, 'backup', 'running', ?, ?)`, fixture.orgID, model.Now(), model.Now()); err != nil {
		t.Fatalf("insert running job: %v", err)
	}
	if _, err := st.DB().Exec(`INSERT INTO snapshots (id, organization_id, backup_job_id, database_server_id, backup_id,
		database_name, database_type, filename, locked, started_at, created_at) VALUES ('snap-running', ?, 'job-running',
		NULL, NULL, '/data/app.db', 'sqlite', 'archive.db.gz', 0, ?, ?)`, fixture.orgID, model.Now(), model.Now()); err != nil {
		t.Fatalf("insert running snapshot: %v", err)
	}

	svc := New(st, nil, nil, 1)
	if err := svc.RequestSnapshotDeletion(fixture.orgID, "snap-locked", false); err != ErrLocked {
		t.Fatalf("locked request error = %v, want ErrLocked", err)
	}
	if err := svc.RequestSnapshotDeletion(fixture.orgID, "snap-running", false); err != ErrJobInProgress {
		t.Fatalf("in-progress request error = %v, want ErrJobInProgress", err)
	}

	queued, err := svc.DispatchSnapshotDeletion(fixture.orgID, SnapshotDeletionRequest{
		IDs: []string{fixture.snapID, "snap-locked", "snap-running", "unknown"},
	})
	if err != nil {
		t.Fatalf("dispatch: %v", err)
	}
	if queued != 1 {
		t.Fatalf("queued = %d, want 1", queued)
	}
	snap, err := st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if !snap.Deleting {
		t.Fatalf("snapshot should be marked deleting")
	}
	locked, _ := st.GetSnapshot(fixture.orgID, "snap-locked")
	running, _ := st.GetSnapshot(fixture.orgID, "snap-running")
	if locked.Deleting || running.Deleting {
		t.Fatalf("locked/in-progress snapshots must not be marked deleting")
	}

	svc.processQueuedSnapshotDeletion(context.Background(), fixture.snapID, false)
	if _, err := st.GetSnapshot(fixture.orgID, fixture.snapID); err == nil {
		t.Fatalf("queued snapshot was not deleted")
	}
	if _, err := os.Stat(filepath.Join(fixture.volPath, "archive.db.gz")); !os.IsNotExist(err) {
		t.Fatalf("snapshot file was not removed: %v", err)
	}
}

func TestDeleteSnapshotKeepsFailedVolumeAndRetries(t *testing.T) {
	fixture := newVerifyFixture(t)
	writeStoredFile(t, fixture)
	st := fixture.st

	// An unreachable/unsupported volume whose copy fails to delete.
	broken := &model.Volume{OrganizationID: fixture.orgID, Name: "Broken", Type: "azure", Config: map[string]any{}}
	if err := st.CreateVolume(broken); err != nil {
		t.Fatalf("create broken volume: %v", err)
	}
	if _, err := st.DB().Exec(`INSERT INTO snapshot_files (id, snapshot_id, volume_id, volume_name, status, file_exists, error, created_at)
		VALUES ('file-broken', ?, ?, ?, 'completed', 1, '', ?)`,
		fixture.snapID, broken.ID, broken.Name, model.Now()); err != nil {
		t.Fatalf("insert broken file: %v", err)
	}

	svc := New(st, nil, nil, 1)
	snap, err := st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	deleted, err := svc.deleteSnapshotNow(context.Background(), snap, false)
	if err != nil {
		t.Fatalf("delete snapshot: %v", err)
	}
	if deleted {
		t.Fatalf("snapshot with a failed volume must be kept")
	}
	kept, err := st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("kept snapshot missing: %v", err)
	}
	if kept.Deleting {
		t.Fatalf("deleting flag should be cleared after a failure")
	}
	if len(kept.Files) != 1 || kept.Files[0].ID != "file-broken" || !strings.Contains(kept.Files[0].Error, "not supported") {
		t.Fatalf("expected only the failed copy with its error, got %+v", kept.Files)
	}
	if _, err := os.Stat(filepath.Join(fixture.volPath, "archive.db.gz")); !os.IsNotExist(err) {
		t.Fatalf("healthy copy was not removed: %v", err)
	}

	// Fix the volume and retry: the remaining copy is removed and the snapshot goes.
	healthyPath := t.TempDir()
	if _, err := st.DB().Exec(`UPDATE volumes SET type = 'local', config = ? WHERE id = ?`,
		`{"path":"`+filepath.ToSlash(healthyPath)+`"}`, broken.ID); err != nil {
		t.Fatalf("fix volume: %v", err)
	}
	if err := os.WriteFile(filepath.Join(healthyPath, "archive.db.gz"), []byte("archive"), 0o600); err != nil {
		t.Fatalf("write retry file: %v", err)
	}
	kept, err = st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("reload snapshot: %v", err)
	}
	deleted, err = svc.deleteSnapshotNow(context.Background(), kept, false)
	if err != nil || !deleted {
		t.Fatalf("retry delete = %v, %v; want deleted", deleted, err)
	}
	if _, err := st.GetSnapshot(fixture.orgID, fixture.snapID); err == nil {
		t.Fatalf("snapshot should be deleted after retry")
	}
}

func TestApplyRetentionAllDryRunAndSkipsDeleting(t *testing.T) {
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	vol := &model.Volume{OrganizationID: org.ID, Name: "Local", Type: "local", Config: map[string]any{"path": t.TempDir()}}
	if err := st.CreateVolume(vol); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	srv := &model.DatabaseServer{
		OrganizationID: org.ID, Name: "SQLite", DatabaseType: string(model.DatabaseSQLite),
		ExtraConfig: map[string]any{"database_names": []string{"/data/app.db"}},
	}
	backup := &model.Backup{
		RetentionPolicy: "days", RetentionDays: 7, DatabaseSelectionMode: "all",
		DatabaseNames: []string{"/data/app.db"}, CompressionType: "gzip", CompressionLevel: 6,
	}
	if err := st.CreateServerWithBackup(srv, backup, []string{vol.ID}); err != nil {
		t.Fatalf("create server/backup: %v", err)
	}
	fixed := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	insert := func(id string, created time.Time, locked, deleting int) {
		t.Helper()
		ts := created.UTC().Format(model.TimeFormat)
		if _, err := st.DB().Exec(`INSERT INTO snapshots (id, organization_id, database_server_id, backup_id,
			database_name, database_type, filename, locked, deleting, started_at, created_at)
			VALUES (?, ?, ?, ?, '/data/app.db', 'sqlite', ?, ?, ?, ?, ?)`,
			id, org.ID, srv.ID, backup.ID, id+".db.gz", locked, deleting, ts, ts); err != nil {
			t.Fatalf("insert snapshot %s: %v", id, err)
		}
	}
	insert("expired", fixed.AddDate(0, 0, -10), 0, 0)
	insert("locked-old", fixed.AddDate(0, 0, -10), 1, 0)
	insert("deleting-old", fixed.AddDate(0, 0, -10), 0, 1)
	insert("recent", fixed.AddDate(0, 0, -1), 0, 0)

	svc := New(st, nil, nil, 1)
	svc.now = func() time.Time { return fixed }
	if n, err := svc.ApplyRetentionAll(context.Background(), true); err != nil || n != 1 {
		t.Fatalf("dry run = %d, %v; want 1", n, err)
	}
	if n, err := svc.ApplyRetentionAll(context.Background(), false); err != nil || n != 1 {
		t.Fatalf("cleanup = %d, %v; want 1", n, err)
	}
	if _, err := st.GetSnapshot(org.ID, "expired"); err == nil {
		t.Fatalf("expired snapshot should be deleted")
	}
	if _, err := st.GetSnapshot(org.ID, "locked-old"); err != nil {
		t.Fatalf("locked snapshot should stay: %v", err)
	}
	deleting, err := st.GetSnapshot(org.ID, "deleting-old")
	if err != nil || !deleting.Deleting {
		t.Fatalf("already deleting snapshot should stay marked deleting: %+v err=%v", deleting, err)
	}
	if _, err := st.GetSnapshot(org.ID, "recent"); err != nil {
		t.Fatalf("recent snapshot should stay: %v", err)
	}
}
