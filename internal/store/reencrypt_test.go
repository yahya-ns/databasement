package store_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"databasement/internal/cryptox"
	"databasement/internal/model"
	"databasement/internal/store"
)

func testCipher(t *testing.T, fill byte) *cryptox.Cipher {
	t.Helper()
	key := make([]byte, 32)
	for i := range key {
		key[i] = fill
	}
	cipher, err := cryptox.NewCipher(key)
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	return cipher
}

func openReencryptStore(t *testing.T, path string, cipher *cryptox.Cipher) *store.Store {
	t.Helper()
	st, err := store.Open(path, cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

type reencryptFixture struct {
	path          string
	orgID         string
	serverID      string
	volumeID      string
	plainVolumeID string
	channelID     string
	pushoverID    string
	cipher        *cryptox.Cipher
}

func seedReencryptFixture(t *testing.T, path string, cipher *cryptox.Cipher) reencryptFixture {
	t.Helper()
	st := openReencryptStore(t, path, cipher)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	srv := &model.DatabaseServer{
		OrganizationID: org.ID,
		Name:           "DB",
		DatabaseType:   "postgres",
		Host:           "db.local",
		Port:           5432,
		Username:       "user",
		Password:       "db-secret",
		SSHPassword:    "ssh-secret",
		SSHPrivateKey:  "ssh-key-secret",
	}
	backup := &model.Backup{
		RetentionPolicy:       "forever",
		DatabaseSelectionMode: "all",
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := st.CreateServerWithBackup(srv, backup, nil); err != nil {
		t.Fatalf("create server: %v", err)
	}
	vol := &model.Volume{
		OrganizationID: org.ID,
		Name:           "S3",
		Type:           "s3",
		Config:         map[string]any{"bucket": "b", "secret_access_key": "s3-secret"},
	}
	if err := st.CreateVolume(vol); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	localVol := &model.Volume{
		OrganizationID: org.ID,
		Name:           "Local",
		Type:           "local",
		Config:         map[string]any{"path": "/tmp"},
	}
	if err := st.CreateVolume(localVol); err != nil {
		t.Fatalf("create local volume: %v", err)
	}
	// Legacy volume saved before sensitive fields were encrypted: plaintext
	// values must be left untouched by the re-encryption pass.
	now := model.Now()
	if _, err := st.DB().Exec(`INSERT INTO volumes (id, organization_id, name, type, config, created_at, updated_at)
		VALUES (?, ?, ?, 's3', ?, ?, ?)`,
		"legacy-volume", org.ID, "Legacy S3", `{"bucket":"b","secret_access_key":"legacy-plaintext"}`, now, now); err != nil {
		t.Fatalf("insert legacy volume: %v", err)
	}
	channel := &model.NotificationChannel{
		OrganizationID: org.ID,
		Name:           "Hook",
		Type:           "webhook",
		Config:         map[string]any{"url": "https://example.com/hook", "secret": "hook-secret"},
		Enabled:        true,
	}
	if err := st.CreateNotificationChannel(channel); err != nil {
		t.Fatalf("create channel: %v", err)
	}
	pushover := &model.NotificationChannel{
		OrganizationID: org.ID,
		Name:           "Push",
		Type:           "pushover",
		Config:         map[string]any{"token": "push-token", "user_key": "push-key", "priority": 0},
		Enabled:        true,
	}
	if err := st.CreateNotificationChannel(pushover); err != nil {
		t.Fatalf("create pushover channel: %v", err)
	}
	return reencryptFixture{
		path:          path,
		orgID:         org.ID,
		serverID:      srv.ID,
		volumeID:      vol.ID,
		plainVolumeID: "legacy-volume",
		channelID:     channel.ID,
		pushoverID:    pushover.ID,
		cipher:        cipher,
	}
}

func TestReencryptSecretsRotatesKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reencrypt.db")
	oldCipher := testCipher(t, 1)
	newCipher := testCipher(t, 2)
	fixture := seedReencryptFixture(t, path, oldCipher)

	st := openReencryptStore(t, path, newCipher)

	// Before rotating, --check reports the stale values without touching them.
	var rawPasswordBefore string
	if err := st.DB().QueryRow(`SELECT password FROM database_servers WHERE id = ?`, fixture.serverID).Scan(&rawPasswordBefore); err != nil {
		t.Fatalf("read raw password: %v", err)
	}
	check, err := st.ReencryptSecrets([]*cryptox.Cipher{oldCipher}, true)
	if err != nil {
		t.Fatalf("reencrypt check: %v", err)
	}
	if check.Stale != 7 || check.Reencrypted != 0 || check.Unreadable != 0 {
		t.Fatalf("unexpected check report: %+v", check)
	}
	var rawPasswordAfterCheck string
	if err := st.DB().QueryRow(`SELECT password FROM database_servers WHERE id = ?`, fixture.serverID).Scan(&rawPasswordAfterCheck); err != nil {
		t.Fatalf("read raw password: %v", err)
	}
	if rawPasswordAfterCheck != rawPasswordBefore {
		t.Fatalf("--check must not modify stored values")
	}

	report, err := st.ReencryptSecrets([]*cryptox.Cipher{oldCipher}, false)
	if err != nil {
		t.Fatalf("reencrypt: %v", err)
	}
	if report.Current != 0 || report.Stale != 7 || report.Reencrypted != 7 || report.Unreadable != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	byColumn := map[string]store.ReencryptColumnReport{}
	for _, col := range report.Columns {
		byColumn[col.Column] = col
	}
	wantColumns := map[string]int{
		"database_servers.password":        1,
		"database_servers.ssh_password":    1,
		"database_servers.ssh_private_key": 1,
		"volumes.config":                   1,
		"notification_channels.config":     3,
	}
	for column, want := range wantColumns {
		col, ok := byColumn[column]
		if !ok {
			t.Fatalf("missing column report for %s: %+v", column, report.Columns)
		}
		if col.Stale != want || col.Reencrypted != want || col.Unreadable != 0 {
			t.Fatalf("column %s report = %+v, want %d stale/reencrypted", column, col, want)
		}
	}

	// The raw password is now decryptable with the new key only.
	var rawPassword string
	if err := st.DB().QueryRow(`SELECT password FROM database_servers WHERE id = ?`, fixture.serverID).Scan(&rawPassword); err != nil {
		t.Fatalf("read raw password: %v", err)
	}
	if rawPassword == rawPasswordBefore {
		t.Fatalf("stored password was not re-encrypted")
	}
	if plain, err := newCipher.Decrypt(rawPassword); err != nil || plain != "db-secret" {
		t.Fatalf("new key cannot decrypt password: %q, %v", plain, err)
	}
	if _, err := oldCipher.Decrypt(rawPassword); err == nil {
		t.Fatalf("old key should no longer decrypt the stored password")
	}

	// Store reads work with the new key only.
	srv, err := st.GetServer(fixture.orgID, fixture.serverID)
	if err != nil {
		t.Fatalf("get server: %v", err)
	}
	if srv.Password != "db-secret" || srv.SSHPassword != "ssh-secret" || srv.SSHPrivateKey != "ssh-key-secret" {
		t.Fatalf("server secrets not restored: %+v", srv)
	}
	vol, err := st.FindVolume(fixture.volumeID)
	if err != nil {
		t.Fatalf("find volume: %v", err)
	}
	if vol.Config["secret_access_key"] != "s3-secret" || vol.Config["bucket"] != "b" {
		t.Fatalf("volume config not restored: %+v", vol.Config)
	}
	legacy, err := st.FindVolume(fixture.plainVolumeID)
	if err != nil {
		t.Fatalf("find legacy volume: %v", err)
	}
	if legacy.Config["secret_access_key"] != "legacy-plaintext" {
		t.Fatalf("plaintext legacy value changed: %+v", legacy.Config)
	}
	channel, err := st.GetNotificationChannel(fixture.orgID, fixture.channelID)
	if err != nil {
		t.Fatalf("get channel: %v", err)
	}
	if channel.Config["secret"] != "hook-secret" || channel.Config["url"] != "https://example.com/hook" {
		t.Fatalf("channel config not restored: %+v", channel.Config)
	}
	pushover, err := st.GetNotificationChannel(fixture.orgID, fixture.pushoverID)
	if err != nil {
		t.Fatalf("get pushover channel: %v", err)
	}
	if pushover.Config["token"] != "push-token" || pushover.Config["user_key"] != "push-key" {
		t.Fatalf("pushover config not restored: %+v", pushover.Config)
	}

	// Running again is a no-op and --check passes without previous keys.
	again, err := st.ReencryptSecrets([]*cryptox.Cipher{oldCipher}, false)
	if err != nil {
		t.Fatalf("second reencrypt: %v", err)
	}
	if again.Stale != 0 || again.Reencrypted != 0 || again.Unreadable != 0 || again.Current != 7 {
		t.Fatalf("second run should be a no-op: %+v", again)
	}
	clean, err := st.ReencryptSecrets(nil, true)
	if err != nil {
		t.Fatalf("clean check: %v", err)
	}
	if clean.Stale != 0 || clean.Unreadable != 0 || clean.Current != 7 {
		t.Fatalf("unexpected clean check report: %+v", clean)
	}
}

func TestReencryptSecretsLeavesUnreadableUnchanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reencrypt.db")
	oldCipher := testCipher(t, 1)
	newCipher := testCipher(t, 2)
	foreignCipher := testCipher(t, 3)
	fixture := seedReencryptFixture(t, path, oldCipher)

	st := openReencryptStore(t, path, newCipher)
	foreign, err := foreignCipher.Encrypt("foreign-secret")
	if err != nil {
		t.Fatalf("encrypt foreign: %v", err)
	}
	if _, err := st.DB().Exec(`UPDATE database_servers SET password = ? WHERE id = ?`, foreign, fixture.serverID); err != nil {
		t.Fatalf("set foreign password: %v", err)
	}

	// No previous key supplied: every old value is unreadable and unchanged.
	noKeys, err := st.ReencryptSecrets(nil, false)
	if err != nil {
		t.Fatalf("reencrypt without keys: %v", err)
	}
	if noKeys.Unreadable != 7 || noKeys.Reencrypted != 0 {
		t.Fatalf("unexpected report without previous keys: %+v", noKeys)
	}
	var raw string
	if err := st.DB().QueryRow(`SELECT password FROM database_servers WHERE id = ?`, fixture.serverID).Scan(&raw); err != nil {
		t.Fatalf("read password: %v", err)
	}
	if raw != foreign {
		t.Fatalf("unreadable value was modified")
	}

	// With the old key, the other stale values are re-encrypted while the
	// foreign value stays unreadable and unchanged.
	report, err := st.ReencryptSecrets([]*cryptox.Cipher{oldCipher}, false)
	if err != nil {
		t.Fatalf("reencrypt with old key: %v", err)
	}
	if report.Unreadable != 1 || report.Reencrypted != 6 || report.Stale != 6 {
		t.Fatalf("unexpected report with old key: %+v", report)
	}
	if err := st.DB().QueryRow(`SELECT password FROM database_servers WHERE id = ?`, fixture.serverID).Scan(&raw); err != nil {
		t.Fatalf("read password: %v", err)
	}
	if raw != foreign {
		t.Fatalf("unreadable value was modified by reencrypt")
	}
	srv, err := st.FindServer(fixture.serverID)
	if err != nil {
		t.Fatalf("find server: %v", err)
	}
	if srv.SSHPassword != "ssh-secret" {
		t.Fatalf("other server secrets should still be re-encrypted: %+v", srv)
	}
}

func TestReencryptSecretsKeepsConfigJSONShape(t *testing.T) {
	path := filepath.Join(t.TempDir(), "reencrypt.db")
	oldCipher := testCipher(t, 1)
	newCipher := testCipher(t, 2)
	st := openReencryptStore(t, path, oldCipher)
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	vol := &model.Volume{
		OrganizationID: org.ID,
		Name:           "Google",
		Type:           "gdrive",
		Config:         map[string]any{"client_id": "id", "client_secret": "secret", "refresh_token": "refresh", "folder_id": "folder"},
	}
	if err := st.CreateVolume(vol); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close old store: %v", err)
	}

	reopened := openReencryptStore(t, path, newCipher)
	report, err := reopened.ReencryptSecrets([]*cryptox.Cipher{oldCipher}, false)
	if err != nil {
		t.Fatalf("reencrypt: %v", err)
	}
	if report.Stale != 2 || report.Reencrypted != 2 || report.Unreadable != 0 {
		t.Fatalf("unexpected gdrive report: %+v", report)
	}
	var rawConfig string
	if err := reopened.DB().QueryRow(`SELECT config FROM volumes WHERE id = ?`, vol.ID).Scan(&rawConfig); err != nil {
		t.Fatalf("read raw config: %v", err)
	}
	cfg := map[string]any{}
	if err := json.Unmarshal([]byte(rawConfig), &cfg); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if cfg["client_id"] != "id" || cfg["folder_id"] != "folder" {
		t.Fatalf("non-sensitive fields altered: %+v", cfg)
	}
	loaded, err := reopened.FindVolume(vol.ID)
	if err != nil {
		t.Fatalf("find volume: %v", err)
	}
	if loaded.Config["client_secret"] != "secret" || loaded.Config["refresh_token"] != "refresh" {
		t.Fatalf("decrypted config mismatch: %+v", loaded.Config)
	}
}
