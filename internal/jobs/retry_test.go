package jobs

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"databasement/internal/model"
)

func newLocalJob(t *testing.T, orgID string) *model.Job {
	t.Helper()
	job := &model.Job{OrganizationID: orgID, Kind: model.JobKindBackup, DatabaseName: "(all)"}
	return job
}

func setRetrySettings(t *testing.T, svc *Service, tries, timeoutSeconds, backoffSeconds int) {
	t.Helper()
	settings := model.DefaultBackupSettings()
	settings.JobTries = tries
	settings.JobTimeout = timeoutSeconds
	settings.JobBackoff = backoffSeconds
	if err := svc.store.UpdateBackupSettings(settings); err != nil {
		t.Fatalf("update backup settings: %v", err)
	}
}

func TestJobPolicyUsesDefaultsAndStoredSettings(t *testing.T) {
	st := newTestStore(t)
	svc := New(st, nil, nil, 1)

	policy := svc.jobPolicy()
	if policy.tries != model.DefaultJobTries ||
		policy.timeout != time.Duration(model.DefaultJobTimeoutSeconds)*time.Second ||
		policy.backoff != time.Duration(model.DefaultJobBackoffSeconds)*time.Second {
		t.Fatalf("unexpected default policy: %+v", policy)
	}

	settings := model.BackupSettings{
		JobTries:        5,
		JobTimeout:      3600,
		JobBackoff:      120,
		VerifyFiles:     false,
		VerifyFilesCron: "0 3 * * *",
	}
	if err := st.UpdateBackupSettings(settings); err != nil {
		t.Fatalf("update backup settings: %v", err)
	}
	stored, err := st.BackupSettings()
	if err != nil {
		t.Fatalf("read backup settings: %v", err)
	}
	if stored != settings {
		t.Fatalf("stored settings = %+v, want %+v", stored, settings)
	}
	policy = svc.jobPolicy()
	if policy.tries != 5 || policy.timeout != 3600*time.Second || policy.backoff != 120*time.Second {
		t.Fatalf("stored settings not applied to policy: %+v", policy)
	}
}

func TestLocalJobRetriesThenFailsAfterTries(t *testing.T) {
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	svc := New(st, nil, nil, 1)
	setRetrySettings(t, svc, 3, 60, 0)

	job := newLocalJob(t, org.ID)
	if err := st.CreateJob(job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	calls := 0
	svc.execLocalHook = func(ctx context.Context, j *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		calls++
		logs.Log("info", fmt.Sprintf("attempt %d ran", j.Attempts))
		return false, errors.New("boom")
	}

	for attempt := 1; attempt <= 3; attempt++ {
		claimed, err := st.ClaimNextLocalJob()
		if err != nil {
			t.Fatalf("claim attempt %d: %v", attempt, err)
		}
		if claimed.Attempts != attempt {
			t.Fatalf("attempt %d: claimed job attempts = %d", attempt, claimed.Attempts)
		}
		svc.runLocalJob(context.Background(), claimed)
	}
	if calls != 3 {
		t.Fatalf("execution calls = %d, want 3", calls)
	}

	// The third failure exhausts the tries: the job is terminally failed and
	// nothing is left to claim.
	if _, err := st.ClaimNextLocalJob(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expected no more claimable jobs, got %v", err)
	}
	final, err := st.FindJob(job.ID)
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if final.Status != model.JobFailed {
		t.Fatalf("final status = %q, want failed", final.Status)
	}
	if final.Attempts != 3 {
		t.Fatalf("final attempts = %d, want 3", final.Attempts)
	}
	if !strings.Contains(final.ErrorMessage, "boom") {
		t.Fatalf("final error message = %q", final.ErrorMessage)
	}
	if final.CompletedAt == nil {
		t.Fatalf("failed job should have completed_at set")
	}
	if final.NextAttemptAt != nil {
		t.Fatalf("failed job should clear next_attempt_at: %v", *final.NextAttemptAt)
	}

	logs := model.LogsFromJSON(final.Logs)
	countLog := func(level, substr string) int {
		n := 0
		for _, entry := range logs {
			if entry.Level == level && strings.Contains(entry.Message, substr) {
				n++
			}
		}
		return n
	}
	if got := countLog("info", "ran"); got != 3 {
		t.Fatalf("expected logs from all 3 attempts, got %d entries: %+v", got, logs)
	}
	if got := countLog("warning", "Retrying in"); got != 2 {
		t.Fatalf("expected 2 retry warnings, got %d: %+v", got, logs)
	}
	if got := countLog("error", "boom"); got < 1 {
		t.Fatalf("expected final error log entry: %+v", logs)
	}
}

func TestLocalJobWaitsForBackoffBeforeRetrying(t *testing.T) {
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	svc := New(st, nil, nil, 1)
	setRetrySettings(t, svc, 3, 60, 60)

	job := newLocalJob(t, org.ID)
	if err := st.CreateJob(job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	svc.execLocalHook = func(ctx context.Context, j *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		return false, errors.New("temporary failure")
	}
	claimed, err := st.ClaimNextLocalJob()
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	before := time.Now().UTC()
	svc.runLocalJob(context.Background(), claimed)

	// The job is pending again but not claimable until the backoff elapses.
	if _, err := st.ClaimNextLocalJob(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("job should wait for backoff, got claim %v", err)
	}
	requeued, err := st.FindJob(job.ID)
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if requeued.Status != model.JobPending || requeued.Attempts != 1 {
		t.Fatalf("expected pending job after one attempt: %+v", requeued)
	}
	if requeued.NextAttemptAt == nil {
		t.Fatalf("next_attempt_at was not scheduled")
	}
	next := model.ParseTime(*requeued.NextAttemptAt)
	if next.Before(before.Add(55*time.Second)) || next.After(before.Add(65*time.Second)) {
		t.Fatalf("next_attempt_at = %v, want about a minute after %v", next, before)
	}
	// Once the scheduled time passes the job becomes claimable again.
	past := before.Add(-time.Second).Format(model.TimeFormat)
	if _, err := st.DB().Exec(`UPDATE backup_jobs SET next_attempt_at = ? WHERE id = ?`, past, job.ID); err != nil {
		t.Fatalf("rewind next_attempt_at: %v", err)
	}
	again, err := st.ClaimNextLocalJob()
	if err != nil {
		t.Fatalf("claim after backoff: %v", err)
	}
	if again.ID != job.ID || again.Attempts != 2 {
		t.Fatalf("unexpected second claim: %+v", again)
	}
}

func TestLocalJobTimeoutIsRetriedThenFails(t *testing.T) {
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	svc := New(st, nil, nil, 1)
	setRetrySettings(t, svc, 2, 1, 0)

	job := newLocalJob(t, org.ID)
	if err := st.CreateJob(job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	svc.execLocalHook = func(ctx context.Context, j *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		<-ctx.Done()
		return false, ctx.Err()
	}

	start := time.Now()
	claimed, err := st.ClaimNextLocalJob()
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	svc.runLocalJob(context.Background(), claimed)
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("job returned before the timeout elapsed: %s", elapsed)
	}
	// The first timed-out attempt is recorded and requeued for a second try.
	afterFirst, err := st.FindJob(job.ID)
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if afterFirst.Status != model.JobPending || afterFirst.Attempts != 1 || afterFirst.NextAttemptAt == nil {
		t.Fatalf("timed-out job should be pending for retry: %+v", afterFirst)
	}
	if !strings.Contains(afterFirst.ErrorMessage, "timed out after 1s") {
		t.Fatalf("timeout not reported in error message: %q", afterFirst.ErrorMessage)
	}

	start = time.Now()
	retry, err := st.ClaimNextLocalJob()
	if err != nil {
		t.Fatalf("claim retry: %v", err)
	}
	if retry.ID != job.ID || retry.Attempts != 2 {
		t.Fatalf("unexpected retry claim: %+v", retry)
	}
	svc.runLocalJob(context.Background(), retry)
	if elapsed := time.Since(start); elapsed < 900*time.Millisecond {
		t.Fatalf("retry returned before the timeout elapsed: %s", elapsed)
	}

	// The last timed-out attempt fails the job terminally.
	if _, err := st.ClaimNextLocalJob(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("exhausted job should not be requeued, got %v", err)
	}
	final, err := st.FindJob(job.ID)
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if final.Status != model.JobFailed {
		t.Fatalf("status = %q, want failed", final.Status)
	}
	if !strings.Contains(final.ErrorMessage, "timed out after 1s") {
		t.Fatalf("timeout not reported in error message: %q", final.ErrorMessage)
	}
	if final.Attempts != 2 || final.CompletedAt == nil {
		t.Fatalf("final timed-out job mismatch: attempts=%d completed_at=%v", final.Attempts, final.CompletedAt)
	}
}

func TestCancelledLocalJobIsNotRetried(t *testing.T) {
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	svc := New(st, nil, nil, 1)
	setRetrySettings(t, svc, 3, 60, 0)

	job := newLocalJob(t, org.ID)
	if err := st.CreateJob(job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	claimed, err := st.ClaimNextLocalJob()
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if ok, err := st.CancelJob(job.ID); err != nil || !ok {
		t.Fatalf("cancel job: ok=%v err=%v", ok, err)
	}
	svc.execLocalHook = func(ctx context.Context, j *model.Job, logs *logBuffer, started time.Time) (bool, error) {
		return false, errors.New("should not overwrite cancellation")
	}
	svc.runLocalJob(context.Background(), claimed)

	if _, err := st.ClaimNextLocalJob(); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("cancelled job must not be requeued, got %v", err)
	}
	final, err := st.FindJob(job.ID)
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if final.Status != model.JobCancelled {
		t.Fatalf("status = %q, want cancelled", final.Status)
	}
	if final.Attempts != 1 {
		t.Fatalf("cancelled job attempts = %d, want 1", final.Attempts)
	}
}

func TestRequeueExpiredAgentJobsHonorsTriesAndBackoff(t *testing.T) {
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	agent, err := st.CreateAgent(org.ID, "Agent", "hash")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	agentID := agent.ID
	job := &model.Job{OrganizationID: org.ID, Kind: model.JobKindBackup, AgentID: &agentID, DatabaseName: "(all)"}
	if err := st.CreateJob(job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	claimed, err := st.ClaimNextAgentJob(agentID, 60, []string{model.JobKindBackup})
	if err != nil {
		t.Fatalf("claim agent job: %v", err)
	}
	if claimed.Attempts != 1 {
		t.Fatalf("claimed attempts = %d, want 1", claimed.Attempts)
	}
	expireLease := func() {
		t.Helper()
		if _, err := st.DB().Exec(`UPDATE backup_jobs SET lease_expires_at = ? WHERE id = ?`,
			time.Now().UTC().Add(-time.Minute).Format(model.TimeFormat), job.ID); err != nil {
			t.Fatalf("expire lease: %v", err)
		}
	}

	expireLease()
	if n, err := st.RequeueExpiredAgentJobs(2, 30*time.Second); err != nil || n != 1 {
		t.Fatalf("requeue expired: n=%d err=%v", n, err)
	}
	// Backoff keeps the retried job unclaimable until next_attempt_at passes.
	if _, err := st.ClaimNextAgentJob(agentID, 60, []string{model.JobKindBackup}); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("expired agent job should wait for backoff, got %v", err)
	}
	pending, err := st.FindJob(job.ID)
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if pending.Status != model.JobPending || pending.NextAttemptAt == nil {
		t.Fatalf("expected pending job with next_attempt_at: %+v", pending)
	}

	past := time.Now().UTC().Add(-time.Second).Format(model.TimeFormat)
	if _, err := st.DB().Exec(`UPDATE backup_jobs SET next_attempt_at = ? WHERE id = ?`, past, job.ID); err != nil {
		t.Fatalf("rewind next_attempt_at: %v", err)
	}
	reclaimed, err := st.ClaimNextAgentJob(agentID, 60, []string{model.JobKindBackup})
	if err != nil {
		t.Fatalf("reclaim agent job: %v", err)
	}
	if reclaimed.Attempts != 2 {
		t.Fatalf("reclaimed attempts = %d, want 2", reclaimed.Attempts)
	}

	// With maxAttempts=2 this attempt is the last one: expiry fails the job.
	expireLease()
	if n, err := st.RequeueExpiredAgentJobs(2, 30*time.Second); err != nil || n != 1 {
		t.Fatalf("requeue expired at limit: n=%d err=%v", n, err)
	}
	failed, err := st.FindJob(job.ID)
	if err != nil {
		t.Fatalf("find job: %v", err)
	}
	if failed.Status != model.JobFailed || failed.NextAttemptAt != nil {
		t.Fatalf("job should fail after exhausting tries: %+v", failed)
	}
}
