package jobs

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"databasement/internal/model"
)

type fakeChannelSender struct {
	mu       sync.Mutex
	messages []NotificationMessage
	channels []string
}

func (f *fakeChannelSender) Send(_ context.Context, channel *model.NotificationChannel, msg NotificationMessage) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channels = append(f.channels, channel.ID)
	f.messages = append(f.messages, msg)
	return nil
}

func (f *fakeChannelSender) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.channels = nil
	f.messages = nil
}

func newNotifyFixture(t *testing.T) (*Service, *fakeChannelSender, string, string) {
	t.Helper()
	st := newTestStore(t)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	channel := &model.NotificationChannel{
		OrganizationID: org.ID,
		Name:           "Hook",
		Type:           string(model.NotificationTypeWebhook),
		Config:         map[string]any{"url": "https://example.test/hook"},
		Enabled:        true,
	}
	if err := st.CreateNotificationChannel(channel); err != nil {
		t.Fatalf("create channel: %v", err)
	}
	srv := &model.DatabaseServer{
		OrganizationID:               org.ID,
		Name:                         "SQLite",
		DatabaseType:                 string(model.DatabaseSQLite),
		ExtraConfig:                  map[string]any{"database_names": []string{"/data/app.db"}},
		NotificationTrigger:          string(model.NotificationTriggerAll),
		NotificationChannelSelection: string(model.NotificationChannelSelectionAll),
	}
	backup := &model.Backup{
		RetentionPolicy:       "days",
		RetentionDays:         30,
		DatabaseSelectionMode: "all",
		DatabaseNames:         []string{"/data/app.db"},
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := st.CreateServerWithBackup(srv, backup, nil); err != nil {
		t.Fatalf("create server: %v", err)
	}
	sender := &fakeChannelSender{}
	svc := New(st, nil, nil, 1)
	svc.ChannelSenders["webhook"] = sender
	return svc, sender, org.ID, srv.ID
}

func TestNotifyRoutesByTriggerAndEnabled(t *testing.T) {
	svc, sender, orgID, serverID := newNotifyFixture(t)
	disabled := &model.NotificationChannel{
		OrganizationID: orgID, Name: "Off", Type: "webhook",
		Config: map[string]any{"url": "https://example.test/off"}, Enabled: false,
	}
	if err := svc.store.CreateNotificationChannel(disabled); err != nil {
		t.Fatalf("create disabled channel: %v", err)
	}
	job := &model.Job{ID: "job-1", OrganizationID: orgID, DatabaseServerID: &serverID, Kind: model.JobKindBackup, DatabaseName: "app"}

	svc.notifyJobEvent(job, "failure", errors.New("boom"), nil)
	if len(sender.messages) != 1 {
		t.Fatalf("failure notifications = %d, want 1", len(sender.messages))
	}
	msg := sender.messages[0]
	if msg.Event != "BackupFailedNotification" || msg.Type != "failure" || msg.Title != "Backup Failed: SQLite" || msg.ErrorMessage != "boom" {
		t.Fatalf("unexpected failure message: %+v", msg)
	}
	if msg.Fields[0].Value != "SQLite" || msg.Fields[1].Value != "app" {
		t.Fatalf("unexpected failure fields: %+v", msg.Fields)
	}

	sender.reset()
	svc.notifyJobEvent(job, "success", nil, &model.Snapshot{DatabaseName: "app"})
	if len(sender.messages) != 1 || sender.messages[0].Event != "BackupSuccessNotification" || sender.messages[0].Type != "success" {
		t.Fatalf("unexpected success notification: %+v", sender.messages)
	}
	if sender.messages[0].ErrorMessage != "" {
		t.Fatalf("success message should not contain an error: %+v", sender.messages[0])
	}

	// Trigger none suppresses everything.
	server, err := svc.store.FindServer(serverID)
	if err != nil {
		t.Fatalf("find server: %v", err)
	}
	server.NotificationTrigger = string(model.NotificationTriggerNone)
	if err := svc.store.UpdateServerWithBackup(server, nil, nil); err != nil {
		t.Fatalf("update server trigger: %v", err)
	}
	sender.reset()
	svc.notifyJobEvent(job, "failure", errors.New("boom"), nil)
	svc.notifyJobEvent(job, "success", nil, nil)
	if len(sender.messages) != 0 {
		t.Fatalf("trigger none should send nothing, got %+v", sender.messages)
	}

	// Success-only trigger sends success but not failure.
	server.NotificationTrigger = string(model.NotificationTriggerSuccess)
	if err := svc.store.UpdateServerWithBackup(server, nil, nil); err != nil {
		t.Fatalf("update server trigger: %v", err)
	}
	sender.reset()
	svc.notifyJobEvent(job, "failure", errors.New("boom"), nil)
	svc.notifyJobEvent(job, "success", nil, nil)
	if len(sender.messages) != 1 || sender.messages[0].Type != "success" {
		t.Fatalf("success-only trigger mismatch: %+v", sender.messages)
	}
}

func TestNotifySelectedChannelsOnly(t *testing.T) {
	svc, sender, orgID, serverID := newNotifyFixture(t)
	second := &model.NotificationChannel{
		OrganizationID: orgID, Name: "Second", Type: "webhook",
		Config: map[string]any{"url": "https://example.test/second"}, Enabled: true,
	}
	if err := svc.store.CreateNotificationChannel(second); err != nil {
		t.Fatalf("create second channel: %v", err)
	}
	server, err := svc.store.FindServer(serverID)
	if err != nil {
		t.Fatalf("find server: %v", err)
	}
	server.NotificationChannelSelection = string(model.NotificationChannelSelectionSelected)
	server.NotificationChannelIDs = []string{second.ID}
	if err := svc.store.UpdateServerWithBackup(server, nil, nil); err != nil {
		t.Fatalf("update server channels: %v", err)
	}
	job := &model.Job{ID: "job-2", OrganizationID: orgID, DatabaseServerID: &serverID, Kind: model.JobKindRestore, DatabaseName: "app"}
	svc.notifyJobEvent(job, "success", nil, &model.Snapshot{Filename: "app.sql.gz"})
	if len(sender.channels) != 1 || sender.channels[0] != second.ID {
		t.Fatalf("selected channels sent = %v, want [%s]", sender.channels, second.ID)
	}
	msg := sender.messages[0]
	if msg.Event != "RestoreSuccessNotification" || len(msg.Fields) != 3 || msg.Fields[2].Value != "app.sql.gz" {
		t.Fatalf("unexpected restore message: %+v", msg)
	}
}

func TestNotifyOnFinalLocalFailureOnlyAndOnSuccess(t *testing.T) {
	svc, sender, orgID, serverID := newNotifyFixture(t)
	setRetrySettings(t, svc, 2, 60, 0)
	job := &model.Job{OrganizationID: orgID, DatabaseServerID: &serverID, Kind: model.JobKindBackup, DatabaseName: "app"}
	if err := svc.store.CreateJob(job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	svc.execLocalHook = func(_ context.Context, _ *model.Job, logs *logBuffer, _ time.Time) (bool, error) {
		logs.Log("info", "try")
		return false, errors.New("boom")
	}
	for attempt := 1; attempt <= 2; attempt++ {
		claimed, err := svc.store.ClaimNextLocalJob()
		if err != nil {
			t.Fatalf("claim %d: %v", attempt, err)
		}
		svc.runLocalJob(context.Background(), claimed)
		if attempt == 1 && len(sender.messages) != 0 {
			t.Fatalf("retried attempt must not notify failure yet: %+v", sender.messages)
		}
	}
	if len(sender.messages) != 1 || sender.messages[0].Type != "failure" || sender.messages[0].ErrorMessage == "" {
		t.Fatalf("final failure notifications = %+v", sender.messages)
	}

	sender.reset()
	okJob := &model.Job{OrganizationID: orgID, DatabaseServerID: &serverID, Kind: model.JobKindRestore, DatabaseName: "app"}
	if err := svc.store.CreateJob(okJob); err != nil {
		t.Fatalf("create ok job: %v", err)
	}
	svc.execLocalHook = func(_ context.Context, _ *model.Job, _ *logBuffer, _ time.Time) (bool, error) {
		return false, nil
	}
	claimed, err := svc.store.ClaimNextLocalJob()
	if err != nil {
		t.Fatalf("claim ok: %v", err)
	}
	svc.runLocalJob(context.Background(), claimed)
	if len(sender.messages) != 1 || sender.messages[0].Type != "success" {
		t.Fatalf("success notifications = %+v", sender.messages)
	}
}
