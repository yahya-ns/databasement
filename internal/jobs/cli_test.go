package jobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"databasement/internal/model"
	"databasement/internal/store"
)

func newCLIBackupFixture(t *testing.T) (*Service, string, *model.Backup, *model.DatabaseServer) {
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
		BackupsEnabled: true,
	}
	backup := &model.Backup{
		RetentionPolicy:       "forever",
		DatabaseSelectionMode: "all",
		DatabaseNames:         []string{"/data/app.db"},
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := st.CreateServerWithBackup(srv, backup, []string{vol.ID}); err != nil {
		t.Fatalf("create server/backup: %v", err)
	}
	svc := New(st, nil, nil, 1)
	return svc, org.ID, backup, srv
}

func TestRunBackupSyncExecutesLocalJobAndHonorsRetries(t *testing.T) {
	svc, orgID, backup, _ := newCLIBackupFixture(t)
	settings := model.DefaultBackupSettings()
	settings.JobTries = 3
	settings.JobBackoff = 0
	if err := svc.store.UpdateBackupSettings(settings); err != nil {
		t.Fatalf("update settings: %v", err)
	}

	calls := 0
	svc.execLocalHook = func(ctx context.Context, job *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		calls++
		if calls == 1 {
			return false, context.DeadlineExceeded
		}
		return false, nil
	}

	ran, err := svc.RunBackupSync(context.Background(), orgID, backup.ID)
	if err != nil {
		t.Fatalf("RunBackupSync: %v", err)
	}
	if len(ran) != 1 {
		t.Fatalf("expected 1 job result, got %d", len(ran))
	}
	if ran[0].Status != model.JobCompleted || ran[0].Attempts != 2 {
		t.Fatalf("unexpected final job: %+v", ran[0])
	}
	if calls != 2 {
		t.Fatalf("execution calls = %d, want 2", calls)
	}
	// Nothing was started in the background: the job is already final and not
	// claimable again.
	if _, err := svc.store.ClaimNextLocalJob(); err == nil {
		t.Fatalf("completed job should not be claimable")
	}
}

func TestRunBackupConfigSyncRunsForeverRetentionBackup(t *testing.T) {
	svc, orgID, backup, srv := newCLIBackupFixture(t)
	loaded, err := svc.store.GetBackup(orgID, backup.ID)
	if err != nil {
		t.Fatalf("get backup: %v", err)
	}
	if loaded.RetentionPolicy != "forever" {
		t.Fatalf("fixture retention = %q", loaded.RetentionPolicy)
	}

	called := false
	svc.execLocalHook = func(ctx context.Context, job *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		called = true
		if job.BackupID == nil || *job.BackupID != backup.ID || job.DatabaseServerID == nil || *job.DatabaseServerID != srv.ID {
			t.Fatalf("job not linked to backup/server: %+v", job)
		}
		if job.TriggerSource != "manual" {
			t.Fatalf("trigger source = %q, want manual", job.TriggerSource)
		}
		return false, nil
	}
	ran, err := svc.RunBackupConfigSync(context.Background(), loaded)
	if err != nil {
		t.Fatalf("RunBackupConfigSync: %v", err)
	}
	if !called || len(ran) != 1 || ran[0].Status != model.JobCompleted {
		t.Fatalf("forever backup did not run: called=%v ran=%+v", called, ran)
	}

	// TriggerBackup with an explicit ID also resolves forever-retention backups.
	if _, err := svc.TriggerBackup(context.Background(), orgID, backup.ID, nil, "manual"); err != nil {
		t.Fatalf("TriggerBackup by id should work for forever retention: %v", err)
	}
}

func TestRunBackupConfigSyncLeavesAgentJobPending(t *testing.T) {
	svc, orgID, _, _ := newCLIBackupFixture(t)
	agent, err := svc.store.CreateAgent(orgID, "Remote", "hash")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	agentID := agent.ID
	volPath := t.TempDir()
	vol := &model.Volume{OrganizationID: orgID, Name: "Local2", Type: "local", Config: map[string]any{"path": volPath}}
	if err := svc.store.CreateVolume(vol); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	srv := &model.DatabaseServer{
		OrganizationID: orgID,
		Name:           "Remote SQLite",
		DatabaseType:   string(model.DatabaseSQLite),
		ExtraConfig:    map[string]any{"database_names": []string{"/data/app.db"}},
		AgentID:        &agentID,
		BackupsEnabled: true,
	}
	backup := &model.Backup{
		RetentionPolicy:       "forever",
		DatabaseSelectionMode: "selected",
		DatabaseNames:         []string{"/data/app.db"},
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := svc.store.CreateServerWithBackup(srv, backup, []string{vol.ID}); err != nil {
		t.Fatalf("create agent server/backup: %v", err)
	}
	loaded, err := svc.store.GetBackup(orgID, backup.ID)
	if err != nil {
		t.Fatalf("get backup: %v", err)
	}
	called := false
	svc.execLocalHook = func(ctx context.Context, job *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		called = true
		return false, nil
	}
	ran, err := svc.RunBackupConfigSync(context.Background(), loaded)
	if err != nil {
		t.Fatalf("RunBackupConfigSync: %v", err)
	}
	if called {
		t.Fatalf("agent job must not run locally")
	}
	if len(ran) != 1 || ran[0].Status != model.JobPending || ran[0].AgentID == nil || *ran[0].AgentID != agentID {
		t.Fatalf("expected pending agent job, got %+v", ran)
	}
}

func TestRunLocalJobToCompletionFailsExhaustedJob(t *testing.T) {
	svc, orgID, backup, _ := newCLIBackupFixture(t)
	settings := model.DefaultBackupSettings()
	settings.JobTries = 2
	settings.JobBackoff = 0
	if err := svc.store.UpdateBackupSettings(settings); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	calls := 0
	svc.execLocalHook = func(ctx context.Context, job *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		calls++
		return false, context.DeadlineExceeded
	}
	ran, err := svc.RunBackupSync(context.Background(), orgID, backup.ID)
	if err != nil {
		t.Fatalf("RunBackupSync: %v", err)
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2", calls)
	}
	if len(ran) != 1 || ran[0].Status != model.JobFailed || ran[0].Attempts != 2 {
		t.Fatalf("expected failed job after tries: %+v", ran)
	}
	if !strings.Contains(ran[0].ErrorMessage, "timed out") && !strings.Contains(ran[0].ErrorMessage, "deadline") {
		t.Fatalf("unexpected error message: %q", ran[0].ErrorMessage)
	}
}

func TestRunBackupSyncContextCancellationStops(t *testing.T) {
	svc, orgID, backup, _ := newCLIBackupFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := svc.RunBackupSync(ctx, orgID, backup.ID); err == nil {
		t.Fatalf("cancelled context should return an error")
	}
	// The job stays pending for a later run.
	jobsList, err := svc.store.ListJobs(orgID, store.JobFilter{})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobsList) != 1 || jobsList[0].Status != model.JobPending {
		t.Fatalf("cancelled CLI run should leave the job pending: %+v", jobsList)
	}
}
