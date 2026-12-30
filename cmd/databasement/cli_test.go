package main

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/cryptox"
	"databasement/internal/model"
	"databasement/internal/store"

	_ "modernc.org/sqlite"
)

type cliFixture struct {
	dataDir   string
	dbPath    string
	volPath   string
	backupID  string
	serverID  string
	orgID     string
	agentID   string
	agentSrv  string
	agentBkp  string
	sqliteDB  string
	appKeyHex string
}

func newCLIFixture(t *testing.T) cliFixture {
	t.Helper()
	dataDir := t.TempDir()
	dbPath := filepath.Join(dataDir, "databasement.db")
	volPath := t.TempDir()
	sqliteDB := filepath.Join(t.TempDir(), "app.db")

	db, err := sql.Open("sqlite", sqliteDB)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT); INSERT INTO notes (body) VALUES ('hello')`); err != nil {
		db.Close()
		t.Fatalf("seed sqlite: %v", err)
	}
	_ = db.Close()

	key := bytes.Repeat([]byte{7}, 32)
	cipher, err := cryptox.NewCipher(key)
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(dbPath, cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	org, err := st.CreateOrganization("Acme", true)
	if err != nil {
		t.Fatalf("create org: %v", err)
	}
	vol := &model.Volume{OrganizationID: org.ID, Name: "Local", Type: "local", Config: map[string]any{"path": volPath}}
	if err := st.CreateVolume(vol); err != nil {
		t.Fatalf("create volume: %v", err)
	}
	srv := &model.DatabaseServer{
		OrganizationID: org.ID,
		Name:           "SQLite",
		DatabaseType:   string(model.DatabaseSQLite),
		ExtraConfig:    map[string]any{"database_names": []string{sqliteDB}},
		Password:       "db-secret",
		BackupsEnabled: true,
	}
	backup := &model.Backup{
		RetentionPolicy:       "forever",
		DatabaseSelectionMode: "all",
		DatabaseNames:         []string{sqliteDB},
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := st.CreateServerWithBackup(srv, backup, []string{vol.ID}); err != nil {
		t.Fatalf("create server/backup: %v", err)
	}

	agent, err := st.CreateAgent(org.ID, "Remote", "agent-hash")
	if err != nil {
		t.Fatalf("create agent: %v", err)
	}
	agentID := agent.ID
	agentSrv := &model.DatabaseServer{
		OrganizationID: org.ID,
		Name:           "Remote SQLite",
		DatabaseType:   string(model.DatabaseSQLite),
		ExtraConfig:    map[string]any{"database_names": []string{sqliteDB}},
		AgentID:        &agentID,
		BackupsEnabled: true,
	}
	agentBkp := &model.Backup{
		RetentionPolicy:       "forever",
		DatabaseSelectionMode: "all",
		DatabaseNames:         []string{sqliteDB},
		CompressionType:       "gzip",
		CompressionLevel:      6,
	}
	if err := st.CreateServerWithBackup(agentSrv, agentBkp, []string{vol.ID}); err != nil {
		t.Fatalf("create agent server/backup: %v", err)
	}
	// Keep synchronous CLI retries instant in tests.
	settings := model.DefaultBackupSettings()
	settings.JobTries = 2
	settings.JobBackoff = 0
	if err := st.UpdateBackupSettings(settings); err != nil {
		t.Fatalf("update backup settings: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}

	return cliFixture{
		dataDir:   dataDir,
		dbPath:    dbPath,
		volPath:   volPath,
		backupID:  backup.ID,
		serverID:  srv.ID,
		orgID:     org.ID,
		agentID:   agentID,
		agentSrv:  agentSrv.ID,
		agentBkp:  agentBkp.ID,
		sqliteDB:  sqliteDB,
		appKeyHex: hex.EncodeToString(key),
	}
}

func (f cliFixture) useEnv(t *testing.T) {
	t.Helper()
	t.Setenv("DATABASEMENT_DATA_DIR", f.dataDir)
	t.Setenv("DATABASEMENT_DB_PATH", f.dbPath)
	t.Setenv("DATABASEMENT_APP_KEY", f.appKeyHex)
	t.Setenv("DATABASEMENT_APP_PREVIOUS_KEYS", "")
	t.Setenv("DATABASEMENT_URL", "")
	t.Setenv("DATABASEMENT_AGENT_TOKEN", "")
}

func runCLIForTest(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	err := runCLI(args, &stdout, &stderr)
	return stdout.String(), stderr.String(), err
}

func TestBackupCommandRunsBackupByBackupID(t *testing.T) {
	fixture := newCLIFixture(t)
	fixture.useEnv(t)

	stdout, stderr, err := runCLIForTest(t, "backup", "--backup", fixture.backupID)
	if err != nil {
		t.Fatalf("backup command failed: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, "Running backup SQLite") || !strings.Contains(stdout, ": completed") {
		t.Fatalf("unexpected output: %s", stdout)
	}
	if !strings.Contains(stdout, "snapshot ") {
		t.Fatalf("expected snapshot id in output: %s", stdout)
	}

	// A snapshot archive was written to the local volume.
	entries, err := os.ReadDir(fixture.volPath)
	if err != nil {
		t.Fatalf("read volume dir: %v", err)
	}
	if len(entries) != 1 || !strings.HasSuffix(entries[0].Name(), ".gz") {
		t.Fatalf("expected one gzip archive in volume, got %v", entries)
	}

	// The job and snapshot are persisted as completed.
	cipher, err := cryptox.NewCipher(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(fixture.dbPath, cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()
	jobsList, err := st.ListJobs(fixture.orgID, store.JobFilter{})
	if err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	if len(jobsList) != 1 || jobsList[0].Status != model.JobCompleted || jobsList[0].SnapshotID == "" {
		t.Fatalf("unexpected jobs after CLI backup: %+v", jobsList)
	}
	if jobsList[0].TriggerSource != "manual" {
		t.Fatalf("CLI backup trigger source = %q, want manual", jobsList[0].TriggerSource)
	}
	snaps, err := st.ListSnapshots(fixture.orgID, store.SnapshotFilter{})
	if err != nil {
		t.Fatalf("list snapshots: %v", err)
	}
	if len(snaps) != 1 || snaps[0].Filename == "" {
		t.Fatalf("expected one snapshot, got %+v", snaps)
	}
}

func TestBackupCommandAliasServerAndOrg(t *testing.T) {
	fixture := newCLIFixture(t)
	fixture.useEnv(t)

	// Alias backup:run with --server runs the server's primary backup.
	stdout, stderr, err := runCLIForTest(t, "backup:run", "--server", fixture.serverID)
	if err != nil {
		t.Fatalf("backup:run --server failed: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, ": completed") {
		t.Fatalf("unexpected --server output: %s", stdout)
	}

	// --org runs every enabled backup, including the "forever" retention one
	// and the agent-backed server (queued, not executed locally).
	stdout, stderr, err = runCLIForTest(t, "backup", "--org", fixture.orgID)
	if err != nil {
		t.Fatalf("backup --org failed: %v\nstdout: %s\nstderr: %s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, "Running backup SQLite") || !strings.Contains(stdout, "Running backup Remote SQLite") {
		t.Fatalf("expected both backups to run: %s", stdout)
	}
	if !strings.Contains(stdout, "queued for agent") {
		t.Fatalf("expected agent backup to be queued: %s", stdout)
	}
	if !strings.Contains(stdout, ": completed") {
		t.Fatalf("expected local backup to complete: %s", stdout)
	}
}

func TestBackupCommandFailsOnBrokenBackup(t *testing.T) {
	fixture := newCLIFixture(t)
	fixture.useEnv(t)

	// Point the backup at a database file that does not exist.
	cipher, err := cryptox.NewCipher(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(fixture.dbPath, cipher)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	backup, err := st.FindBackup(fixture.backupID)
	if err != nil {
		t.Fatalf("find backup: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "missing.db")
	backup.DatabaseNames = []string{missing}
	volumeIDs := make([]string, 0, len(backup.Volumes))
	for _, vol := range backup.Volumes {
		volumeIDs = append(volumeIDs, vol.ID)
	}
	if err := st.UpdateBackup(backup, volumeIDs); err != nil {
		t.Fatalf("update backup: %v", err)
	}
	srv, err := st.FindServer(fixture.serverID)
	if err != nil {
		t.Fatalf("find server: %v", err)
	}
	srv.ExtraConfig = map[string]any{"database_names": []string{missing}}
	if err := st.UpdateServerWithBackup(srv, nil, nil); err != nil {
		t.Fatalf("update server: %v", err)
	}
	_ = st.Close()

	stdout, stderr, err := runCLIForTest(t, "backup", "--backup", fixture.backupID)
	if err == nil {
		t.Fatalf("expected backup command to fail for missing database; stdout=%s stderr=%s", stdout, stderr)
	}
	if !strings.Contains(stdout, ": failed") && !strings.Contains(stderr, "failed") {
		t.Fatalf("expected failure details; stdout=%s stderr=%s", stdout, stderr)
	}
}

func TestBackupCommandValidationAndHelp(t *testing.T) {
	fixture := newCLIFixture(t)
	fixture.useEnv(t)

	for _, args := range [][]string{
		{"backup"},
		{"backup", "--backup", fixture.backupID, "--server", fixture.serverID},
		{"backup", "--backup"},
		{"backup", "--unknown"},
		{"backup", "positional"},
	} {
		if _, _, err := runCLIForTest(t, args...); err == nil {
			t.Fatalf("expected error for %v", args)
		}
	}
	if _, _, err := runCLIForTest(t, "backup", "--backup", "does-not-exist"); err == nil {
		t.Fatalf("expected error for unknown backup id")
	}
	if _, _, err := runCLIForTest(t, "backup", "--server", "does-not-exist"); err == nil {
		t.Fatalf("expected error for unknown server id")
	}
	if _, _, err := runCLIForTest(t, "backup", "--org", "does-not-exist"); err == nil {
		t.Fatalf("expected error for unknown organization id")
	}

	for _, args := range [][]string{
		{"help"},
		{"--help"},
		{"backup", "--help"},
		{"backup", "-h"},
		{"reencrypt-secrets", "--help"},
		{"verify-files", "--help"},
		{"cleanup-snapshots", "--help"},
		{"version"},
	} {
		stdout, _, err := runCLIForTest(t, args...)
		if err != nil {
			t.Fatalf("%v returned error: %v", args, err)
		}
		if strings.TrimSpace(stdout) == "" {
			t.Fatalf("%v produced no output", args)
		}
	}
	stdout, _, err := runCLIForTest(t, "help")
	if err != nil {
		t.Fatalf("help: %v", err)
	}
	for _, want := range []string{"backup", "reencrypt-secrets", "verify-files", "cleanup-snapshots", "agent", "version"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("help output missing %q: %s", want, stdout)
		}
	}
	if _, _, err := runCLIForTest(t, "nope"); err == nil {
		t.Fatalf("unknown command should fail")
	}
	if _, _, err := runCLIForTest(t, "backup", "--org", fixture.orgID, "--server", fixture.serverID); err == nil {
		t.Fatalf("conflicting targets should fail")
	}
}

func TestReencryptSecretsCommandRotatesKeys(t *testing.T) {
	fixture := newCLIFixture(t)
	fixture.useEnv(t)

	oldKey := fixture.appKeyHex
	newKey := hex.EncodeToString(bytes.Repeat([]byte{9}, 32))

	// Current key is the new key; the old key is supplied via the env var.
	t.Setenv("DATABASEMENT_APP_KEY", newKey)
	t.Setenv("DATABASEMENT_APP_PREVIOUS_KEYS", oldKey)

	// --check reports stale values and exits non-zero without modifying them.
	stdout, _, err := runCLIForTest(t, "reencrypt-secrets", "--check")
	if err == nil {
		t.Fatalf("--check should fail while values still need the previous key: %s", stdout)
	}
	if !strings.Contains(stdout, "Needs previous key") {
		t.Fatalf("unexpected --check output: %s", stdout)
	}

	// Re-encrypt with the previous key from the environment.
	stdout, _, err = runCLIForTest(t, "reencrypt-secrets")
	if err != nil {
		t.Fatalf("reencrypt-secrets failed: %v\n%s", err, stdout)
	}
	if !strings.Contains(stdout, "Re-encrypted 1 value(s)") {
		t.Fatalf("unexpected reencrypt output: %s", stdout)
	}

	// With the old key removed, --check now succeeds.
	t.Setenv("DATABASEMENT_APP_PREVIOUS_KEYS", "")
	stdout, _, err = runCLIForTest(t, "reencrypt-secrets", "--check")
	if err != nil {
		t.Fatalf("--check after rotation failed: %v\n%s", err, stdout)
	}
	if !strings.Contains(stdout, "encrypted with the current key") {
		t.Fatalf("unexpected post-rotation output: %s", stdout)
	}

	// The stored password is readable with the new key and not the old one.
	newCipher, err := cryptox.NewCipher(bytes.Repeat([]byte{9}, 32))
	if err != nil {
		t.Fatalf("new cipher: %v", err)
	}
	oldCipher, err := cryptox.NewCipher(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatalf("old cipher: %v", err)
	}
	var raw string
	rawDB, err := sql.Open("sqlite", fixture.dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if err := rawDB.QueryRow(`SELECT password FROM database_servers WHERE id = ?`, fixture.serverID).Scan(&raw); err != nil {
		rawDB.Close()
		t.Fatalf("read raw password: %v", err)
	}
	_ = rawDB.Close()
	if plain, err := newCipher.Decrypt(raw); err != nil || plain != "db-secret" {
		t.Fatalf("new key decrypt = %q, %v", plain, err)
	}
	if _, err := oldCipher.Decrypt(raw); err == nil {
		t.Fatalf("old key should no longer decrypt the stored password")
	}

	// Store opened with the new key reads the server secret.
	st, err := store.Open(fixture.dbPath, newCipher)
	if err != nil {
		t.Fatalf("open store with new key: %v", err)
	}
	defer st.Close()
	srv, err := st.GetServer(fixture.orgID, fixture.serverID)
	if err != nil {
		t.Fatalf("get server: %v", err)
	}
	if srv.Password != "db-secret" {
		t.Fatalf("password after rotation = %q", srv.Password)
	}
}

func TestReencryptSecretsCommandPreviousKeyFlagAndUnreadable(t *testing.T) {
	fixture := newCLIFixture(t)
	fixture.useEnv(t)

	oldKey := fixture.appKeyHex
	newKey := hex.EncodeToString(bytes.Repeat([]byte{9}, 32))
	t.Setenv("DATABASEMENT_APP_KEY", newKey)
	t.Setenv("DATABASEMENT_APP_PREVIOUS_KEYS", "")

	// Without the old key the value is unreadable and the command fails,
	// leaving the stored value unchanged.
	stdout, _, err := runCLIForTest(t, "reencrypt-secrets")
	if err == nil {
		t.Fatalf("expected failure when no previous key can decrypt the value: %s", stdout)
	}
	if !strings.Contains(stdout, "Unreadable") {
		t.Fatalf("unexpected unreadable output: %s", stdout)
	}

	// Supplying the old key via --previous-key succeeds.
	stdout, _, err = runCLIForTest(t, "reencrypt-secrets", "--previous-key", oldKey)
	if err != nil {
		t.Fatalf("reencrypt with --previous-key failed: %v\n%s", err, stdout)
	}
	if !strings.Contains(stdout, "Re-encrypted 1 value(s)") {
		t.Fatalf("unexpected output: %s", stdout)
	}

	// Alias key:reencrypt and --previous-key=value form work.
	stdout, _, err = runCLIForTest(t, "key:reencrypt", "--check", "--previous-key="+oldKey)
	if err != nil {
		t.Fatalf("key:reencrypt alias failed: %v\n%s", err, stdout)
	}
}

func TestVerifyFilesAndCleanupSnapshotsCommands(t *testing.T) {
	fixture := newCLIFixture(t)
	fixture.useEnv(t)

	// Run a backup so a snapshot and file exist, then verify.
	if _, stderr, err := runCLIForTest(t, "backup", "--backup", fixture.backupID); err != nil {
		t.Fatalf("backup failed: %v\n%s", err, stderr)
	}
	stdout, stderr, err := runCLIForTest(t, "verify-files")
	if err != nil {
		t.Fatalf("verify-files failed: %v\n%s\n%s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, "1 snapshot(s), 1 file(s) checked, 0 missing") {
		t.Fatalf("unexpected verify-files output: %s", stdout)
	}

	// cleanup-snapshots --dry-run runs without starting the server.
	stdout, stderr, err = runCLIForTest(t, "cleanup-snapshots", "--dry-run")
	if err != nil {
		t.Fatalf("cleanup-snapshots failed: %v\n%s\n%s", err, stdout, stderr)
	}
	if !strings.Contains(stdout, "0 expired snapshot(s) would be deleted") {
		t.Fatalf("unexpected cleanup output: %s", stdout)
	}
	if _, _, err := runCLIForTest(t, "cleanup-snapshots", "--bogus"); err == nil {
		t.Fatalf("unknown cleanup option should fail")
	}
	if _, _, err := runCLIForTest(t, "verify-files", "--bogus"); err == nil {
		t.Fatalf("unknown verify-files option should fail")
	}
}
