package jobs

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"databasement/internal/cryptox"
	"databasement/internal/model"
	"databasement/internal/store"
)

func snap(id string, created time.Time, dbName string) model.Snapshot {
	return model.Snapshot{
		ID:           id,
		DatabaseName: dbName,
		CreatedAt:    created.UTC().Format(model.TimeFormat),
	}
}

func snapIDs(snaps []model.Snapshot) []string {
	ids := make([]string, 0, len(snaps))
	for _, s := range snaps {
		ids = append(ids, s.ID)
	}
	return ids
}

func sameIDs(got []model.Snapshot, want ...string) bool {
	ids := snapIDs(got)
	if len(ids) != len(want) {
		return false
	}
	for i := range want {
		if ids[i] != want[i] {
			return false
		}
	}
	return true
}

func TestExpiredByDays(t *testing.T) {
	now := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	snapshots := []model.Snapshot{
		snap("old", now.AddDate(0, 0, -8), "app"),
		snap("edge", now.AddDate(0, 0, -7), "app"), // exactly on the cutoff
		snap("recent", now.AddDate(0, 0, -1), "app"),
		{ID: "bad-time", DatabaseName: "app", CreatedAt: "not-a-time"},
	}

	if got := expiredByDays(snapshots, 0, now); got != nil {
		t.Fatalf("retentionDays <= 0 should expire nothing, got %v", snapIDs(got))
	}
	if got := expiredByDays(snapshots, -3, now); got != nil {
		t.Fatalf("negative retentionDays should expire nothing, got %v", snapIDs(got))
	}
	got := expiredByDays(snapshots, 7, now)
	if !sameIDs(got, "old") {
		t.Fatalf("expiredByDays = %v, want [old]", snapIDs(got))
	}

	// A snapshot just one second before the cutoff expires.
	oneSecBefore := now.AddDate(0, 0, -7).Add(-time.Second)
	got = expiredByDays([]model.Snapshot{snap("before", oneSecBefore, "app")}, 7, now)
	if !sameIDs(got, "before") {
		t.Fatalf("snapshot before cutoff should expire, got %v", snapIDs(got))
	}
}

func TestSelectForPeriodWeeklyAndMonthly(t *testing.T) {
	// Wednesday 2026-03-11. The current week starts Monday 2026-03-09.
	now := time.Date(2026, 3, 11, 12, 0, 0, 0, time.UTC)
	snapshots := []model.Snapshot{
		snap("wed", time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC), "app"),    // current week, newest
		snap("mon", time.Date(2026, 3, 9, 0, 0, 0, 0, time.UTC), "app"),     // current week, older
		snap("sun", time.Date(2026, 3, 8, 23, 0, 0, 0, time.UTC), "app"),    // previous week, newest
		snap("prev", time.Date(2026, 3, 4, 9, 0, 0, 0, time.UTC), "app"),    // previous week, older
		snap("older", time.Date(2026, 2, 25, 9, 0, 0, 0, time.UTC), "app"),  // two weeks back
		snap("oldest", time.Date(2026, 2, 10, 9, 0, 0, 0, time.UTC), "app"), // outside every window
	}

	if got := selectForPeriod(snapshots, 0, now, true); len(got) != 0 {
		t.Fatalf("0 periods should select nothing, got %v", snapIDs(got))
	}
	got := selectForPeriod(snapshots, 1, now, true)
	if !sameIDs(got, "wed") {
		t.Fatalf("1 weekly period = %v, want [wed]", snapIDs(got))
	}
	got = selectForPeriod(snapshots, 2, now, true)
	if !sameIDs(got, "wed", "sun") {
		t.Fatalf("2 weekly periods = %v, want [wed sun]", snapIDs(got))
	}
	got = selectForPeriod(snapshots, 3, now, true)
	if !sameIDs(got, "wed", "sun", "older") {
		t.Fatalf("3 weekly periods = %v, want [wed sun older]", snapIDs(got))
	}
	got = selectForPeriod(snapshots, 10, now, true)
	if !sameIDs(got, "wed", "sun", "older", "oldest") {
		t.Fatalf("10 weekly periods = %v, want [wed sun older oldest]", snapIDs(got))
	}
	// Empty older periods add nothing.
	got = selectForPeriod(snapshots, 15, now, true)
	if !sameIDs(got, "wed", "sun", "older", "oldest") {
		t.Fatalf("15 weekly periods = %v, want [wed sun older oldest]", snapIDs(got))
	}

	// Monthly periods are calendar months.
	monthly := []model.Snapshot{
		snap("mar-new", time.Date(2026, 3, 10, 9, 0, 0, 0, time.UTC), "app"),
		snap("mar-old", time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), "app"),
		snap("feb-new", time.Date(2026, 2, 28, 23, 0, 0, 0, time.UTC), "app"),
		snap("feb-old", time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), "app"),
		snap("jan", time.Date(2026, 1, 20, 9, 0, 0, 0, time.UTC), "app"),
	}
	if got := selectForPeriod(monthly, 1, now, false); !sameIDs(got, "mar-new") {
		t.Fatalf("1 monthly period = %v, want [mar-new]", snapIDs(got))
	}
	if got := selectForPeriod(monthly, 3, now, false); !sameIDs(got, "mar-new", "feb-new", "jan") {
		t.Fatalf("3 monthly periods = %v, want [mar-new feb-new jan]", snapIDs(got))
	}
}

func TestExpiredByGFS(t *testing.T) {
	backup := &model.Backup{
		RetentionPolicy: "gfs",
		GfsKeepDaily:    2,
		GfsKeepWeekly:   2,
		GfsKeepMonthly:  1,
	}
	now := time.Date(2026, 3, 11, 12, 0, 0, 0, time.UTC)
	snapshots := []model.Snapshot{
		snap("d1", time.Date(2026, 3, 11, 8, 0, 0, 0, time.UTC), "app"),
		snap("d2", time.Date(2026, 3, 10, 8, 0, 0, 0, time.UTC), "app"),
		snap("w1", time.Date(2026, 3, 8, 8, 0, 0, 0, time.UTC), "app"),
		snap("w-old", time.Date(2026, 3, 3, 8, 0, 0, 0, time.UTC), "app"),
		snap("feb", time.Date(2026, 2, 20, 8, 0, 0, 0, time.UTC), "app"),
		snap("jan", time.Date(2026, 1, 5, 8, 0, 0, 0, time.UTC), "app"),
		snap("other-db", time.Date(2025, 1, 1, 8, 0, 0, 0, time.UTC), "other"),
	}

	expired := expiredByGFS(snapshots, backup, now)
	if !sameIDs(expired, "w-old", "feb", "jan") {
		t.Fatalf("expiredByGFS = %v, want [w-old feb jan]", snapIDs(expired))
	}

	// The "other" database keeps its own daily slot instead of being consumed
	// by app's larger history.
	if got := expiredByGFS([]model.Snapshot{snap("other-old", time.Date(2025, 1, 1, 8, 0, 0, 0, time.UTC), "other")},
		&model.Backup{GfsKeepDaily: 1}, now); len(got) != 0 {
		t.Fatalf("newest snapshot per database should be kept, got %v", snapIDs(got))
	}

	// All tiers zero means nothing expires.
	if got := expiredByGFS(snapshots, &model.Backup{RetentionPolicy: "gfs"}, now); got != nil {
		t.Fatalf("GFS with no tiers should expire nothing, got %v", snapIDs(got))
	}
	if got := expiredByGFS(snapshots, &model.Backup{RetentionPolicy: "gfs", GfsKeepDaily: 5}, now); len(got) == 0 {
		t.Fatalf("daily-only GFS should expire old snapshots")
	}
}

func TestFilterPatternAndHelpers(t *testing.T) {
	names := []string{"app_prod", "app_dev", "analytics", "", "App_Staging"}

	if _, err := FilterPattern(names, ""); err == nil || !IsValidation(err) {
		t.Fatalf("blank pattern should be a validation error, got %v", err)
	}
	if _, err := FilterPattern(names, "["); err == nil || !IsValidation(err) {
		t.Fatalf("invalid regex should be a validation error, got %v", err)
	}

	filtered, err := FilterPattern(names, "^app_")
	if err != nil {
		t.Fatalf("FilterPattern: %v", err)
	}
	want := []string{"app_prod", "app_dev", "App_Staging"}
	if fmt.Sprint(filtered) != fmt.Sprint(want) {
		t.Fatalf("FilterPattern = %v, want %v", filtered, want)
	}

	filtered, err = FilterPattern(names, "^analytics$")
	if err != nil || len(filtered) != 1 || filtered[0] != "analytics" {
		t.Fatalf("exact pattern = %v, %v", filtered, err)
	}

	cleaned := filterNames([]string{" a ", "b", "", "a", "c", "  ", "b"})
	if fmt.Sprint(cleaned) != "[a b c]" {
		t.Fatalf("filterNames = %v", cleaned)
	}

	if got := RetentionDescription(&model.Backup{RetentionPolicy: "days", RetentionDays: 14}); got != "14 days" {
		t.Fatalf("RetentionDescription days = %q", got)
	}
	if got := RetentionDescription(&model.Backup{RetentionPolicy: "gfs", GfsKeepDaily: 7, GfsKeepWeekly: 4, GfsKeepMonthly: 12}); got != "GFS 7d/4w/12m" {
		t.Fatalf("RetentionDescription gfs = %q", got)
	}
	if got := RetentionDescription(&model.Backup{RetentionPolicy: "forever"}); got != "forever" {
		t.Fatalf("RetentionDescription forever = %q", got)
	}
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	cipher, err := cryptox.NewCipher(bytes.Repeat([]byte{3}, 32))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "jobs.db"), cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestApplyRetentionDeletesExpiredUnlockedSnapshots(t *testing.T) {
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
		OrganizationID: org.ID,
		Name:           "SQLite",
		DatabaseType:   string(model.DatabaseSQLite),
		ExtraConfig:    map[string]any{"database_names": []string{"/data/app.db"}},
	}
	backup := &model.Backup{
		RetentionPolicy:       "days",
		RetentionDays:         7,
		DatabaseSelectionMode: "all",
		DatabaseNames:         []string{"/data/app.db"},
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := st.CreateServerWithBackup(srv, backup, []string{vol.ID}); err != nil {
		t.Fatalf("create server/backup: %v", err)
	}

	fixed := time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC)
	insert := func(id string, created time.Time, locked bool) {
		t.Helper()
		ts := created.UTC().Format(model.TimeFormat)
		if _, err := st.DB().Exec(`INSERT INTO snapshots (id, organization_id, database_server_id, backup_id,
			database_name, database_type, filename, locked, started_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, org.ID, srv.ID, backup.ID, "/data/app.db", "sqlite", id+".db.gz", boolToInt(locked), ts, ts); err != nil {
			t.Fatalf("insert snapshot %s: %v", id, err)
		}
	}
	insert("expired-1", fixed.AddDate(0, 0, -10), false)
	insert("expired-2", fixed.AddDate(0, 0, -8), false)
	insert("locked-old", fixed.AddDate(0, 0, -30), true)
	insert("recent", fixed.AddDate(0, 0, -2), false)

	svc := New(st, nil, nil, 1)
	svc.now = func() time.Time { return fixed }

	if deleted := svc.ApplyRetention(context.Background(), backup.ID); deleted != 2 {
		t.Fatalf("ApplyRetention deleted %d, want 2", deleted)
	}
	remaining, err := st.ListSnapshotsForBackup(backup.ID)
	if err != nil {
		t.Fatalf("list snapshots: %v", err)
	}
	if len(remaining) != 2 {
		t.Fatalf("expected 2 remaining snapshots, got %v", snapIDs(remaining))
	}
	if remaining[0].ID != "locked-old" || !remaining[0].Locked {
		t.Fatalf("locked snapshot should be kept, got %+v", remaining[0])
	}
	if remaining[1].ID != "recent" {
		t.Fatalf("recent snapshot should be kept, got %s", remaining[1].ID)
	}

	// "forever" leaves everything alone.
	if _, err := st.DB().Exec(`UPDATE backups SET retention_policy = 'forever' WHERE id = ?`, backup.ID); err != nil {
		t.Fatalf("update policy: %v", err)
	}
	if deleted := svc.ApplyRetention(context.Background(), backup.ID); deleted != 0 {
		t.Fatalf("forever policy deleted %d snapshots", deleted)
	}
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func TestRunDueSchedules(t *testing.T) {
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

	due := &model.Schedule{OrganizationID: org.ID, Name: "Every minute", Expression: "* * * * *"}
	if err := st.CreateSchedule(due); err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	notDue := &model.Schedule{OrganizationID: org.ID, Name: "Midnight", Expression: "0 0 * * *"}
	if err := st.CreateSchedule(notDue); err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	fixed := time.Date(2026, 1, 5, 10, 0, 5, 0, time.UTC)
	watermark := "2026-01-05T09:59:30Z"
	for _, id := range []string{due.ID, notDue.ID} {
		if _, err := st.DB().Exec(`UPDATE backup_schedules SET last_checked_at = ? WHERE id = ?`, watermark, id); err != nil {
			t.Fatalf("set watermark: %v", err)
		}
	}

	// Attach the backup to the due schedule only.
	backup.BackupScheduleID = &due.ID
	if err := st.UpdateBackup(backup, []string{vol.ID}); err != nil {
		t.Fatalf("attach schedule: %v", err)
	}

	svc := New(st, nil, nil, 1)
	svc.now = func() time.Time { return fixed }
	// Registered but not started: triggered jobs stay pending for the test.
	svc.RunDueSchedules(context.Background())

	jobsList, err := st.ListJobs(org.ID, store.JobFilter{})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobsList) != 1 {
		t.Fatalf("expected 1 scheduled job, got %d: %+v", len(jobsList), jobsList)
	}
	job := jobsList[0]
	if job.Kind != model.JobKindBackup || job.TriggerSource != "scheduled" || job.Status != model.JobPending {
		t.Fatalf("unexpected scheduled job: %+v", job)
	}
	if job.DatabaseName != "/data/app.db" {
		t.Fatalf("unexpected job database name: %q", job.DatabaseName)
	}
	if job.BackupID == nil || *job.BackupID != backup.ID {
		t.Fatalf("job not linked to backup: %+v", job)
	}

	// The due schedule's watermark advanced, the other one stayed put.
	checked, err := st.GetSchedule(org.ID, due.ID)
	if err != nil {
		t.Fatalf("get due schedule: %v", err)
	}
	if checked.LastCheckedAt == nil || *checked.LastCheckedAt != fixed.Format(model.TimeFormat) {
		t.Fatalf("due schedule watermark = %v, want %s", checked.LastCheckedAt, fixed.Format(model.TimeFormat))
	}
	untouched, err := st.GetSchedule(org.ID, notDue.ID)
	if err != nil {
		t.Fatalf("get not-due schedule: %v", err)
	}
	if untouched.LastCheckedAt == nil || *untouched.LastCheckedAt != watermark {
		t.Fatalf("not-due schedule watermark changed: %v", untouched.LastCheckedAt)
	}

	// Running again at the same instant does not fire a second job.
	svc.RunDueSchedules(context.Background())
	jobsList, err = st.ListJobs(org.ID, store.JobFilter{})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobsList) != 1 {
		t.Fatalf("schedule fired twice at the same instant: %d jobs", len(jobsList))
	}

	// Cancelled context stops the scheduler without touching schedules.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	svc2 := New(st, nil, nil, 1)
	svc2.now = func() time.Time { return fixed.Add(time.Minute) }
	svc2.RunDueSchedules(ctx)
	jobsList, err = st.ListJobs(org.ID, store.JobFilter{})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobsList) != 1 {
		t.Fatalf("cancelled scheduler context should not fire jobs, got %d", len(jobsList))
	}
}

func TestRunDueSchedulesRecordsPreflightFailure(t *testing.T) {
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
		OrganizationID: org.ID,
		Name:           "SQLite",
		DatabaseType:   string(model.DatabaseSQLite),
		ExtraConfig:    map[string]any{"database_names": []string{"/data/app.db"}},
	}
	// Pattern mode without a pattern fails preflight in TriggerBackup.
	backup := &model.Backup{
		RetentionPolicy:        "days",
		RetentionDays:          30,
		DatabaseSelectionMode:  "pattern",
		DatabaseIncludePattern: "",
		CompressionType:        "gzip",
		CompressionLevel:       6,
	}
	if err := st.CreateServerWithBackup(srv, backup, []string{vol.ID}); err != nil {
		t.Fatalf("create server/backup: %v", err)
	}
	sched := &model.Schedule{OrganizationID: org.ID, Name: "Hourly", Expression: "0 * * * *"}
	if err := st.CreateSchedule(sched); err != nil {
		t.Fatalf("create schedule: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE backup_schedules SET last_checked_at = ? WHERE id = ?`, "2026-01-05T09:00:00Z", sched.ID); err != nil {
		t.Fatalf("set watermark: %v", err)
	}
	backup.BackupScheduleID = &sched.ID
	if err := st.UpdateBackup(backup, []string{vol.ID}); err != nil {
		t.Fatalf("attach schedule: %v", err)
	}

	svc := New(st, nil, nil, 1)
	svc.now = func() time.Time { return time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC) }
	svc.RunDueSchedules(context.Background())

	jobsList, err := st.ListJobs(org.ID, store.JobFilter{})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobsList) != 1 {
		t.Fatalf("expected 1 failed job for preflight failure, got %d", len(jobsList))
	}
	if jobsList[0].Status != model.JobFailed || jobsList[0].TriggerSource != "scheduled" {
		t.Fatalf("unexpected failed scheduled job: %+v", jobsList[0])
	}
	if jobsList[0].ErrorMessage == "" {
		t.Fatalf("expected error message on failed scheduled job")
	}
}
