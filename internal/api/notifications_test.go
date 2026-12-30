package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"databasement/internal/jobs"
	"databasement/internal/model"
)

type httpWebhookSender struct{}

func (httpWebhookSender) Send(ctx context.Context, channel *model.NotificationChannel, msg jobs.NotificationMessage) error {
	url, _ := channel.Config["url"].(string)
	data, _ := json.Marshal(msg)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(string(data)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret, _ := channel.Config["secret"].(string); secret != "" {
		req.Header.Set("X-Webhook-Token", secret)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return errors.New("http error")
	}
	return nil
}

type capturedHook struct {
	mu     sync.Mutex
	events []string
	tokens []string
	bodies []jobs.NotificationMessage
}

func (c *capturedHook) handler(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	var msg jobs.NotificationMessage
	_ = json.Unmarshal(raw, &msg)
	c.mu.Lock()
	c.events = append(c.events, msg.Event)
	c.tokens = append(c.tokens, r.Header.Get("X-Webhook-Token"))
	c.bodies = append(c.bodies, msg)
	c.mu.Unlock()
	w.WriteHeader(http.StatusOK)
}

func (c *capturedHook) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.events)
}

func TestNotificationChannelsCRUDAuthorizationAndSecrets(t *testing.T) {
	e := newTestEnv(t)
	e.jobs.ChannelSenders["webhook"] = httpWebhookSender{}
	admin, _ := e.setupAdmin()
	e.createUser(admin, map[string]any{"name": "Viewer", "email": "viewer@example.com", "role": "viewer", "password": "password123", "password_confirmation": "password123"})
	e.createUser(admin, map[string]any{"name": "Member", "email": "member@example.com", "role": "member", "password": "password123", "password_confirmation": "password123"})
	e.createUser(admin, map[string]any{"name": "Org Admin", "email": "orgadmin@example.com", "role": "admin", "password": "password123", "password_confirmation": "password123"})
	viewer, _ := e.login("viewer@example.com", "password123")
	member, _ := e.login("member@example.com", "password123")
	orgAdmin, _ := e.login("orgadmin@example.com", "password123")

	hook := &capturedHook{}
	hookSrv := httptest.NewServer(http.HandlerFunc(hook.handler))
	defer hookSrv.Close()

	st, raw, _ := e.do(newJarClient(), http.MethodGet, "/api/v1/notification-channels", nil, nil)
	requireStatus(t, st, http.StatusUnauthorized, raw)

	st, raw, _ = e.do(viewer, http.MethodGet, "/api/v1/notification-channels", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	body := decodeObj(t, raw)
	if len(fieldArr(t, body, "channels")) != 0 || len(fieldArr(t, body, "types")) != len(model.NotificationChannelTypes) {
		t.Fatalf("unexpected initial channels/types: %v", body)
	}
	if fieldObj(t, body, "can")["manage"] != false {
		t.Fatalf("viewer must not manage notifications: %v", body["can"])
	}

	payload := map[string]any{"name": "Alerts", "type": "webhook", "config": map[string]any{"url": hookSrv.URL, "secret": "s3cr3t-value"}}
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/notification-channels", payload, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
	st, raw, _ = e.do(member, http.MethodPost, "/api/v1/notification-channels", payload, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	st, raw, _ = e.do(orgAdmin, http.MethodPost, "/api/v1/notification-channels", payload, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), "s3cr3t-value") {
		t.Fatalf("secret leaked in create response: %s", raw)
	}
	channel := fieldObj(t, decodeObj(t, raw), "channel")
	id := fieldStr(channel, "id")
	if channel["enabled"] != true || fieldObj(t, channel, "config")["secret"] != "" {
		t.Fatalf("unexpected created channel: %v", channel)
	}
	secrets := fieldArr(t, channel, "stored_secrets")
	if len(secrets) != 1 || secrets[0] != "secret" {
		t.Fatalf("stored_secrets = %v, want [secret]", secrets)
	}

	var storedConfig string
	if err := e.st.DB().QueryRow(`SELECT config FROM notification_channels WHERE id = ?`, id).Scan(&storedConfig); err != nil {
		t.Fatalf("load stored config: %v", err)
	}
	if strings.Contains(storedConfig, "s3cr3t-value") {
		t.Fatalf("secret stored in plaintext: %s", storedConfig)
	}

	// Invalid payloads are rejected.
	for _, bad := range []map[string]any{
		{"name": "", "type": "webhook"},
		{"name": "Bad", "type": "nope"},
	} {
		st, raw, _ = e.do(orgAdmin, http.MethodPost, "/api/v1/notification-channels", bad, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// Blank secret on update keeps the stored value; type cannot change.
	st, raw, _ = e.do(orgAdmin, http.MethodPut, "/api/v1/notification-channels/"+id, map[string]any{
		"name": "Alerts Renamed", "type": "email", "config": map[string]any{},
	}, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	st, raw, _ = e.do(orgAdmin, http.MethodPut, "/api/v1/notification-channels/"+id, map[string]any{
		"name": "Alerts Renamed", "config": map[string]any{"url": hookSrv.URL, "secret": ""}, "enabled": false,
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	updated := fieldObj(t, decodeObj(t, raw), "channel")
	if fieldStr(updated, "name") != "Alerts Renamed" || updated["enabled"] != false {
		t.Fatalf("channel not updated: %v", updated)
	}
	stored, err := e.st.GetNotificationChannel(fieldStr(updated, "organization_id"), id)
	if err != nil || stored == nil || stored.Config["secret"] != "s3cr3t-value" {
		t.Fatalf("stored secret was not preserved: %v err=%v", stored, err)
	}

	// Disabled channel cannot be tested.
	st, raw, _ = e.do(orgAdmin, http.MethodPost, "/api/v1/notification-channels/"+id+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != false || hook.count() != 0 {
		t.Fatalf("disabled channel test should fail without sending: %s", raw)
	}
	// Enable and test: the fake sender performs a real HTTP POST to our test server.
	st, raw, _ = e.do(orgAdmin, http.MethodPut, "/api/v1/notification-channels/"+id, map[string]any{
		"name": "Alerts Renamed", "config": map[string]any{"url": hookSrv.URL, "secret": ""}, "enabled": true,
	}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(orgAdmin, http.MethodPost, "/api/v1/notification-channels/"+id+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true || hook.count() != 1 {
		t.Fatalf("test notification did not send: %s count=%d", raw, hook.count())
	}
	hook.mu.Lock()
	if hook.events[0] != "BackupFailedNotification" || hook.tokens[0] != "s3cr3t-value" {
		t.Fatalf("unexpected webhook test payload: event=%q token=%q", hook.events[0], hook.tokens[0])
	}
	hook.mu.Unlock()
	st, raw, _ = e.do(viewer, http.MethodPost, "/api/v1/notification-channels/"+id+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)

	// Channel list is scoped to the caller's organization.
	otherOrg, err := e.st.CreateOrganization("Other", false)
	if err != nil {
		t.Fatalf("create other org: %v", err)
	}
	other := &model.NotificationChannel{OrganizationID: otherOrg.ID, Name: "Other hook", Type: "webhook", Config: map[string]any{"url": hookSrv.URL}, Enabled: true}
	if err := e.st.CreateNotificationChannel(other); err != nil {
		t.Fatalf("create other channel: %v", err)
	}
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/notification-channels", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if len(fieldArr(t, decodeObj(t, raw), "channels")) != 1 {
		t.Fatalf("channel list should be organization scoped: %s", raw)
	}

	st, raw, _ = e.do(orgAdmin, http.MethodDelete, "/api/v1/notification-channels/"+id, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(viewer, http.MethodDelete, "/api/v1/notification-channels/"+id, nil, xhr())
	requireStatus(t, st, http.StatusForbidden, raw)
}

func TestServerNotificationRoutingOnBackupJob(t *testing.T) {
	e := newTestEnv(t)
	e.jobs.ChannelSenders["webhook"] = httpWebhookSender{}
	admin, _ := e.setupAdmin()
	hook := &capturedHook{}
	hookSrv := httptest.NewServer(http.HandlerFunc(hook.handler))
	defer hookSrv.Close()

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/notification-channels", map[string]any{
		"name": "Hook", "type": "webhook", "config": map[string]any{"url": hookSrv.URL, "secret": "abc"},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	channelID := fieldStr(fieldObj(t, decodeObj(t, raw), "channel"), "id")

	volDir := t.TempDir()
	vol := e.createVolume(admin, "Local", volDir)
	dbPath := filepath.Join(t.TempDir(), "app.db")
	createSQLiteDB(t, dbPath)

	payload := sqliteServerPayload("Prod", dbPath, fieldStr(vol, "id"), "")
	payload["notification_trigger"] = "success"
	payload["notification_channel_selection"] = "selected"
	payload["notification_channel_ids"] = []string{channelID}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", payload, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	server := fieldObj(t, decodeObj(t, raw), "server")
	serverID := fieldStr(server, "id")
	if fieldStr(server, "notification_trigger") != "success" || fieldStr(server, "notification_channel_selection") != "selected" {
		t.Fatalf("server notification settings not saved: %v", server)
	}
	ids := fieldArr(t, server, "notification_channel_ids")
	if len(ids) != 1 || ids[0] != channelID {
		t.Fatalf("server notification_channel_ids = %v, want [%s]", ids, channelID)
	}

	// Invalid trigger and foreign channel IDs are rejected.
	bad := sqliteServerPayload("Bad Trigger", dbPath, fieldStr(vol, "id"), "")
	bad["notification_trigger"] = "sometimes"
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", bad, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	bad = sqliteServerPayload("Bad Channel", dbPath, fieldStr(vol, "id"), "")
	bad["notification_channel_ids"] = []string{"missing"}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers", bad, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)

	// A successful backup notifies the selected channel.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+serverID+"/backup", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobsArr := fieldArr(t, decodeObj(t, raw), "jobs")
	jobID := fieldStr(jobsArr[0].(map[string]any), "id")
	e.waitJob(admin, jobID, model.JobCompleted)
	// The job row is marked completed before the notification is dispatched,
	// so wait briefly for the webhook to arrive.
	deadline := time.Now().Add(5 * time.Second)
	for hook.count() != 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if hook.count() != 1 {
		t.Fatalf("success notification count = %d, want 1", hook.count())
	}
	hook.mu.Lock()
	if hook.events[0] != "BackupSuccessNotification" || hook.bodies[0].Type != "success" {
		t.Fatalf("unexpected success notification: %+v", hook.bodies[0])
	}
	if len(hook.bodies[0].Fields) < 2 || hook.bodies[0].Fields[1].Value == "" {
		t.Fatalf("notification fields missing: %+v", hook.bodies[0].Fields)
	}
	hook.mu.Unlock()

	// Switching the trigger to failure suppresses success notifications.
	payload["notification_trigger"] = "failure"
	payload["notification_channel_ids"] = []string{channelID}
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/servers/"+serverID, payload, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+serverID+"/backup", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID = fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	e.waitJob(admin, jobID, model.JobCompleted)
	if hook.count() != 1 {
		t.Fatalf("failure-only trigger should not notify on success; count=%d", hook.count())
	}
}
