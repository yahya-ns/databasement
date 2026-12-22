package api_test

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/model"
	"databasement/internal/testutil"
)

func sftpVolumePayload(name string, srv *testutil.SFTPServer, root string, extra map[string]any) map[string]any {
	cfg := map[string]any{
		"host":     srv.Host,
		"port":     srv.Port,
		"username": srv.Username,
		"root":     root,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return map[string]any{"name": name, "type": "sftp", "config": cfg}
}

func sftpProbeLeftovers(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if strings.HasPrefix(name, ".databasement-probe-") || strings.HasSuffix(name, ".part") {
			found = append(found, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk sftp root: %v", err)
	}
	return found
}

func TestSFTPVolumeEncryptionRedactionAndConnection(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")
	const secret = "super-secret-sftp-password"
	root := t.TempDir()
	srv := testutil.StartSFTPServer(t, root, "backup", secret)
	sftpRoot := testutil.SFTPPathForLocal(root)
	dbPath := filepath.Join(e.dir, "test.db")

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		sftpVolumePayload("SFTP Backups", srv, sftpRoot, map[string]any{"password": secret}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	if strings.Contains(string(raw), secret) {
		t.Fatalf("volume response leaked secret: %s", raw)
	}
	vol := fieldObj(t, decodeObj(t, raw), "volume")
	volID := fieldStr(vol, "id")
	cfg := fieldObj(t, vol, "config")
	if v, ok := cfg["password"]; ok && v != "" {
		t.Fatalf("password should be redacted, got %v", v)
	}
	if fieldStr(cfg, "port") != itoa(int64(srv.Port)) {
		t.Fatalf("port not normalized: %v", cfg["port"])
	}

	rawCfg := rawVolumeConfig(t, dbPath, volID)
	encrypted, _ := rawCfg["password"].(string)
	if encrypted == "" || encrypted == secret || strings.Contains(encrypted, secret) {
		t.Fatalf("password should be encrypted at rest, got %q", encrypted)
	}
	stored, err := e.st.GetVolume(orgID, volID)
	if err != nil {
		t.Fatalf("get stored volume: %v", err)
	}
	if stored.Config["password"] != secret {
		t.Fatalf("stored password did not decrypt: %v", stored.Config["password"])
	}

	// Connection test writes, reads and deletes a probe file.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("SFTP test connection should succeed: %s", raw)
	}
	if leftovers := sftpProbeLeftovers(t, root); len(leftovers) != 0 {
		t.Fatalf("probe files left behind: %v", leftovers)
	}

	// Updating with a blank password keeps the stored encrypted password.
	update := sftpVolumePayload("SFTP Renamed", srv, sftpRoot, map[string]any{"password": "", "timeout": 30})
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, update, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	rawCfg = rawVolumeConfig(t, dbPath, volID)
	if rawCfg["password"] == "" || rawCfg["password"] == secret {
		t.Fatalf("updated password should remain encrypted at rest: %v", rawCfg["password"])
	}
	stored, err = e.st.GetVolume(orgID, volID)
	if err != nil || stored.Config["password"] != secret {
		t.Fatalf("blank update should retain stored password, err=%v stored=%v", err, stored)
	}

	// Wrong password fails clearly without leaking the secret.
	badPayload := sftpVolumePayload("Wrong Password", srv, sftpRoot, map[string]any{"password": "wrong-secret-value"})
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", badPayload, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	badID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+badID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	failed := decodeObj(t, raw)
	if failed["success"] != false || fieldStr(failed, "message") == "" {
		t.Fatalf("expected clear connection failure, got %s", raw)
	}
	if strings.Contains(string(raw), "wrong-secret-value") || strings.Contains(string(raw), secret) {
		t.Fatalf("failure message leaked the password: %s", raw)
	}
}

func TestSFTPPrivateKeyAuthAndCredentialSwitch(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	root := t.TempDir()
	_, pub, privateKey := testutil.NewSSHKey(t, "key-secret")
	srv := testutil.StartSFTPServer(t, root, "keyuser", "pw-secret", pub)
	sftpRoot := testutil.SFTPPathForLocal(root)
	dbPath := filepath.Join(e.dir, "test.db")

	// Start with password auth, then switch to an encrypted private key.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		sftpVolumePayload("Private Key", srv, sftpRoot, map[string]any{"password": "pw-secret"}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")

	switchPayload := sftpVolumePayload("Private Key", srv, sftpRoot, map[string]any{
		"password":       "",
		"private_key":    privateKey,
		"key_passphrase": "key-secret",
	})
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, switchPayload, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	for _, leaked := range []string{"pw-secret", "key-secret", "PRIVATE KEY"} {
		if strings.Contains(string(raw), leaked) {
			t.Fatalf("update response leaked %q: %s", leaked, raw)
		}
	}
	updated := fieldObj(t, decodeObj(t, raw), "volume")
	updatedCfg := fieldObj(t, updated, "config")
	if _, ok := updatedCfg["password"]; ok {
		t.Fatalf("old password should be cleared when switching auth: %v", updatedCfg)
	}
	if v, ok := updatedCfg["private_key"]; ok && v != "" {
		t.Fatalf("private_key should be redacted, got %q", v)
	}
	if v, ok := updatedCfg["key_passphrase"]; ok && v != "" {
		t.Fatalf("key_passphrase should be redacted, got %q", v)
	}
	rawCfg := rawVolumeConfig(t, dbPath, volID)
	for _, key := range []string{"private_key", "key_passphrase"} {
		val, _ := rawCfg[key].(string)
		if val == "" || strings.Contains(val, "PRIVATE KEY") || strings.Contains(val, "key-secret") {
			t.Fatalf("%s should be encrypted at rest, got %q", key, val)
		}
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("private key SFTP test connection should succeed: %s", raw)
	}
	if leftovers := sftpProbeLeftovers(t, root); len(leftovers) != 0 {
		t.Fatalf("probe files left behind: %v", leftovers)
	}

	// Blank sensitive fields on a normal update preserve the stored private key.
	rootUpdate := sftpVolumePayload("Private Key", srv, sftpRoot, map[string]any{
		"private_key":    "",
		"key_passphrase": "",
		"timeout":        20,
	})
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID, rootUpdate, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	rawCfg = rawVolumeConfig(t, dbPath, volID)
	if rawCfg["private_key"] == "" {
		t.Fatalf("blank private_key update should retain stored key")
	}

	// Switching back to password clears the private key and passphrase.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID,
		sftpVolumePayload("Private Key", srv, sftpRoot, map[string]any{"password": "pw-secret"}), xhr())
	requireStatus(t, st, http.StatusOK, raw)
	rawCfg = rawVolumeConfig(t, dbPath, volID)
	if _, ok := rawCfg["private_key"]; ok {
		t.Fatalf("private_key should be cleared when switching to password: %v", rawCfg)
	}
	if _, ok := rawCfg["key_passphrase"]; ok {
		t.Fatalf("key_passphrase should be cleared when switching to password: %v", rawCfg)
	}
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("password SFTP test connection after switching back should succeed: %s", raw)
	}

	// Neither credential on create is rejected.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes",
		sftpVolumePayload("No Creds", srv, sftpRoot, map[string]any{}), xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	// Both credentials at once are rejected.
	both := sftpVolumePayload("Both Creds", srv, sftpRoot, map[string]any{
		"password": "pw-secret", "private_key": privateKey,
	})
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes", both, xhr())
	requireStatus(t, st, http.StatusUnprocessableEntity, raw)
}

func TestSFTPVolumeValidation(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	base := func() map[string]any {
		return map[string]any{
			"host": "sftp.example.com", "port": 22, "username": "backup", "password": "secret",
		}
	}
	cases := []struct {
		name   string
		config map[string]any
	}{
		{"missing host", func() map[string]any { c := base(); delete(c, "host"); return c }()},
		{"bad host chars", func() map[string]any { c := base(); c["host"] = "bad host"; return c }()},
		{"missing username", func() map[string]any { c := base(); delete(c, "username"); return c }()},
		{"missing credentials", func() map[string]any { c := base(); delete(c, "password"); return c }()},
		{"port zero", func() map[string]any { c := base(); c["port"] = 0; return c }()},
		{"port too high", func() map[string]any { c := base(); c["port"] = 70000; return c }()},
		{"fractional port", func() map[string]any { c := base(); c["port"] = 22.5; return c }()},
		{"port text", func() map[string]any { c := base(); c["port"] = "abc"; return c }()},
		{"timeout zero", func() map[string]any { c := base(); c["timeout"] = 0; return c }()},
		{"fractional timeout", func() map[string]any { c := base(); c["timeout"] = 1.5; return c }()},
		{"root traversal", func() map[string]any { c := base(); c["root"] = "/backups/../escape"; return c }()},
		{"root backslash", func() map[string]any { c := base(); c["root"] = `\\server\share`; return c }()},
		{"root nul", func() map[string]any { c := base(); c["root"] = "/data\x00/evil"; return c }()},
		{"root too long", func() map[string]any { c := base(); c["root"] = "/" + strings.Repeat("a", 500); return c }()},
		{"private key too long", func() map[string]any {
			c := base()
			delete(c, "password")
			c["private_key"] = strings.Repeat("k", 10001)
			return c
		}()},
		{"both credentials", func() map[string]any {
			c := base()
			c["private_key"] = "-----BEGIN OPENSSH PRIVATE KEY-----"
			return c
		}()},
	}
	for _, tc := range cases {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
			"name": tc.name, "type": "sftp", "config": tc.config,
		}, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// Defaults and numeric strings are normalized.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Defaults", "type": "sftp", "config": map[string]any{
			"host": "sftp.example.com", "username": "backup", "password": "secret",
		},
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	cfg := fieldObj(t, fieldObj(t, decodeObj(t, raw), "volume"), "config")
	if fieldStr(cfg, "port") != "22" || fieldStr(cfg, "timeout") != "10" || fieldStr(cfg, "root") != "/" {
		t.Fatalf("unexpected SFTP defaults: %v", cfg)
	}
}

func TestSFTPBackupRestoreVerifyAndDelete(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	const secret = "backup-secret-sftp-password"
	root := t.TempDir()
	srv := testutil.StartSFTPServer(t, root, "backup", secret)
	sftpRoot := testutil.SFTPPathForLocal(root)

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		sftpVolumePayload("SFTP Backups", srv, sftpRoot, map[string]any{"password": secret}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")

	dbPath := filepath.Join(e.dir, "sftp-sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers",
		sqliteServerPayload("SFTP SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srvInfo := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srvInfo, "id")
	backupID := fieldStr(fieldObj(t, srvInfo, "backup"), "id")

	// Backup uploads the archive to the SFTP volume.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers/"+srvID+"/backup",
		map[string]any{"backup_id": backupID}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	jobID := fieldStr(fieldArr(t, decodeObj(t, raw), "jobs")[0].(map[string]any), "id")
	e.waitJob(admin, jobID, model.JobCompleted)

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	snaps := fieldArr(t, decodeObj(t, raw), "snapshots")
	if len(snaps) != 1 {
		t.Fatalf("expected 1 snapshot, got %d: %s", len(snaps), raw)
	}
	snap := snaps[0].(map[string]any)
	snapID := fieldStr(snap, "id")

	var storedFile string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && !strings.HasPrefix(d.Name(), ".") {
			storedFile = path
		}
		return nil
	})
	if err != nil || storedFile == "" {
		t.Fatalf("expected archive on SFTP server, err=%v file=%q", err, storedFile)
	}
	stored, err := os.ReadFile(storedFile)
	if err != nil || len(stored) < 2 || stored[0] != 0x1f || stored[1] != 0x8b {
		t.Fatalf("stored archive is not a gzip file (err=%v len=%d)", err, len(stored))
	}

	// Snapshot download streams the same archive back from SFTP.
	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if string(raw) != string(stored) {
		t.Fatalf("downloaded archive differs from SFTP file")
	}

	// Restore downloads the archive from SFTP and restores the database.
	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJobID := fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id")
	e.waitJob(admin, restoreJobID, model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore from SFTP did not restore data: count=%d", got)
	}

	// File verification finds the stored file.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result := fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "files") != 1 || fieldInt(result, "missing_files") != 0 {
		t.Fatalf("unexpected verify result: %v", result)
	}

	// Deleting the snapshot removes the remote file.
	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	e.waitSnapshotDeleted(admin, snapID)
	if _, err := os.Stat(storedFile); !os.IsNotExist(err) {
		t.Fatalf("snapshot delete left SFTP file: %v", err)
	}
}
