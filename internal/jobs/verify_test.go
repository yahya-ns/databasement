package jobs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"databasement/internal/model"
	"databasement/internal/store"
)

type verifyFixture struct {
	st      *store.Store
	orgID   string
	volID   string
	volPath string
	snapID  string
	fileID  string
}

func newVerifyFixture(t *testing.T) verifyFixture {
	t.Helper()
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	volPath := t.TempDir()
	vol := &model.Volume{OrganizationID: org.ID, Name: "Local", Type: "local", Config: map[string]any{"path": volPath}}
	if err := st.CreateVolume(vol); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	srv := &model.DatabaseServer{
		OrganizationID: org.ID,
		Name:           "SQLite",
		DatabaseType:   string(model.DatabaseSQLite),
		ExtraConfig:    map[string]any{"database_names": []string{"/data/app.db"}},
	}
	backup := &model.Backup{
		RetentionPolicy:       "days",
		RetentionDays:         30,
		DatabaseSelectionMode: "all",
		DatabaseNames:         []string{"/data/app.db"},
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := st.CreateServerWithBackup(srv, backup, []string{vol.ID}); err != nil {
		t.Fatalf("create server/backup: %v", err)
	}
	ts := model.Now()
	const snapID = "snap-1"
	const fileID = "file-1"
	filename := "archive.db.gz"
	if _, err := st.DB().Exec(`INSERT INTO snapshots (id, organization_id, database_server_id, backup_id,
		database_name, database_type, filename, locked, started_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, ?)`,
		snapID, org.ID, srv.ID, backup.ID, "/data/app.db", "sqlite", filename, ts, ts); err != nil {
		t.Fatalf("insert snapshot: %v", err)
	}
	if _, err := st.DB().Exec(`INSERT INTO snapshot_files (id, snapshot_id, volume_id, volume_name, status, file_exists, error, created_at)
		VALUES (?, ?, ?, ?, 'completed', 1, '', ?)`, fileID, snapID, vol.ID, vol.Name, ts); err != nil {
		t.Fatalf("insert snapshot file: %v", err)
	}
	return verifyFixture{st: st, orgID: org.ID, volID: vol.ID, volPath: volPath, snapID: snapID, fileID: fileID}
}

func writeStoredFile(t *testing.T, fixture verifyFixture) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(fixture.volPath, "archive.db.gz"), []byte("archive"), 0o600); err != nil {
		t.Fatalf("write stored file: %v", err)
	}
}

func TestVerifySnapshotFilesMarksMissing(t *testing.T) {
	fixture := newVerifyFixture(t)
	writeStoredFile(t, fixture)

	svc := New(fixture.st, nil, nil, 1)
	fixed := time.Date(2026, 4, 1, 6, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixed }

	// The stored file exists: the copy stays present and gets a timestamp.
	result, err := svc.VerifySnapshotFiles(context.Background(), fixture.orgID)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if result.Snapshots != 1 || result.Files != 1 || result.MissingFiles != 0 || result.NewlyMissing != 0 {
		t.Fatalf("unexpected result for existing file: %+v", result)
	}
	snap, err := fixture.st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if snap.FileMissing || !snap.Files[0].FileExists {
		t.Fatalf("existing file should not be missing: %+v", snap)
	}
	if snap.Files[0].FileVerifiedAt == nil || *snap.Files[0].FileVerifiedAt != fixed.Format(model.TimeFormat) {
		t.Fatalf("file was not stamped as verified: %+v", snap.Files[0])
	}

	// Deleting the file from the volume marks the snapshot as missing once.
	if err := os.Remove(filepath.Join(fixture.volPath, "archive.db.gz")); err != nil {
		t.Fatalf("remove file: %v", err)
	}
	result, err = svc.VerifySnapshotFiles(context.Background(), fixture.orgID)
	if err != nil {
		t.Fatalf("verify after delete: %v", err)
	}
	if result.MissingFiles != 1 || result.NewlyMissing != 1 {
		t.Fatalf("unexpected result after delete: %+v", result)
	}
	snap, err = fixture.st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if !snap.FileMissing || snap.Files[0].FileExists {
		t.Fatalf("deleted file should be flagged missing: %+v", snap)
	}

	// A second pass reports the file as missing but not newly missing.
	result, err = svc.VerifySnapshotFiles(context.Background(), fixture.orgID)
	if err != nil {
		t.Fatalf("second verify: %v", err)
	}
	if result.MissingFiles != 1 || result.NewlyMissing != 0 {
		t.Fatalf("newly missing should only count the transition: %+v", result)
	}
}

func TestVerifySnapshotFilesKeepsStateForUnreachableVolume(t *testing.T) {
	fixture := newVerifyFixture(t)
	// Point the file at an unsupported volume type so the filesystem lookup
	// fails like an unreachable remote storage.
	broken := &model.Volume{OrganizationID: fixture.orgID, Name: "Broken", Type: "sftp", Config: map[string]any{}}
	if err := fixture.st.CreateVolume(broken); err != nil {
		t.Fatalf("create broken volume: %v", err)
	}
	if _, err := fixture.st.DB().Exec(`UPDATE snapshot_files SET volume_id = ?, volume_name = ? WHERE id = ?`,
		broken.ID, broken.Name, fixture.fileID); err != nil {
		t.Fatalf("update file volume: %v", err)
	}

	svc := New(fixture.st, nil, nil, 1)
	fixed := time.Date(2026, 4, 1, 6, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixed }
	result, err := svc.VerifySnapshotFiles(context.Background(), fixture.orgID)
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if result.MissingFiles != 0 || result.NewlyMissing != 0 {
		t.Fatalf("unreachable volume must not change the state: %+v", result)
	}
	snap, err := fixture.st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if !snap.Files[0].FileExists || snap.FileMissing {
		t.Fatalf("state should be preserved when the volume is unreachable: %+v", snap)
	}
	if snap.Files[0].FileVerifiedAt == nil {
		t.Fatalf("unreachable volume should still be stamped as verified")
	}
}

func TestRunDueSnapshotVerification(t *testing.T) {
	t.Setenv(envVerifyFiles, "")
	t.Setenv(envVerifyFilesCron, "")

	fixture := newVerifyFixture(t)
	writeStoredFile(t, fixture)
	if err := fixture.st.SetSetting(model.SettingVerifyFilesCron, "0 5 * * *"); err != nil {
		t.Fatalf("set cron: %v", err)
	}

	fixed := time.Date(2026, 4, 1, 5, 0, 10, 0, time.UTC)
	svc := New(fixture.st, nil, nil, 1)
	svc.now = func() time.Time { return fixed }

	// Never run before: the daily 05:00 occurrence is due at 05:00:10.
	if err := os.Remove(filepath.Join(fixture.volPath, "archive.db.gz")); err != nil {
		t.Fatalf("remove file: %v", err)
	}
	svc.RunDueSnapshotVerification(context.Background())
	snap, err := fixture.st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if !snap.FileMissing {
		t.Fatalf("scheduled verification did not run: %+v", snap)
	}
	lastRun, ok, err := fixture.st.GetSetting(model.SettingVerifyFilesLastRun)
	if err != nil || !ok || lastRun != fixed.Format(model.TimeFormat) {
		t.Fatalf("last run watermark not stored: %q ok=%v err=%v", lastRun, ok, err)
	}

	// Running again at the same instant does not verify a second time.
	writeStoredFile(t, fixture)
	svc.RunDueSnapshotVerification(context.Background())
	snap, err = fixture.st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if !snap.FileMissing {
		t.Fatalf("verification ran twice at the same instant: %+v", snap)
	}

	// Disabled by setting: even after the next day's window nothing runs.
	if err := fixture.st.SetSetting(model.SettingVerifyFiles, "false"); err != nil {
		t.Fatalf("disable verify: %v", err)
	}
	svc.now = func() time.Time { return fixed.AddDate(0, 0, 1) }
	svc.RunDueSnapshotVerification(context.Background())
	snap, err = fixture.st.GetSnapshot(fixture.orgID, fixture.snapID)
	if err != nil {
		t.Fatalf("get snapshot: %v", err)
	}
	if !snap.FileMissing {
		t.Fatalf("disabled verification should not run: %+v", snap)
	}
	if got, _, _ := fixture.st.GetSetting(model.SettingVerifyFilesLastRun); got != lastRun {
		t.Fatalf("disabled verification should not advance the watermark: %q", got)
	}

	// Invalid cron expression is ignored without panicking or advancing.
	if err := fixture.st.SetSetting(model.SettingVerifyFiles, "true"); err != nil {
		t.Fatalf("enable verify: %v", err)
	}
	if err := fixture.st.SetSetting(model.SettingVerifyFilesCron, "not a cron"); err != nil {
		t.Fatalf("set invalid cron: %v", err)
	}
	svc.now = func() time.Time { return fixed.AddDate(0, 0, 2) }
	svc.RunDueSnapshotVerification(context.Background())
	if got, _, _ := fixture.st.GetSetting(model.SettingVerifyFilesLastRun); got != lastRun {
		t.Fatalf("invalid cron should not advance the watermark: %q", got)
	}
}

func TestVerifyFilesEnvOverridesSettings(t *testing.T) {
	fixture := newVerifyFixture(t)
	svc := New(fixture.st, nil, nil, 1)
	t.Setenv(envVerifyFiles, "")
	t.Setenv(envVerifyFilesCron, "")
	if enabled, expr := svc.verificationPolicy(); !enabled || expr != model.DefaultVerifyFilesCron {
		t.Fatalf("unexpected defaults: enabled=%v expr=%q", enabled, expr)
	}
	if err := fixture.st.SetSetting(model.SettingVerifyFiles, "false"); err != nil {
		t.Fatalf("set setting: %v", err)
	}
	if enabled, _ := svc.verificationPolicy(); enabled {
		t.Fatalf("stored setting should disable verification")
	}
	t.Setenv(envVerifyFiles, "true")
	t.Setenv(envVerifyFilesCron, "0 3 * * *")
	if enabled, expr := svc.verificationPolicy(); !enabled || expr != "0 3 * * *" {
		t.Fatalf("env should override settings: enabled=%v expr=%q", enabled, expr)
	}
	if !strings.Contains(model.DefaultVerifyFilesCron, "5") {
		t.Fatalf("unexpected default cron %q", model.DefaultVerifyFilesCron)
	}
}
