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

func ftpVolumePayload(name string, srv *testutil.FTPServer, root string, extra map[string]any) map[string]any {
	cfg := map[string]any{
		"host":     srv.Host,
		"port":     srv.Port,
		"username": srv.Username,
		"root":     root,
	}
	for k, v := range extra {
		cfg[k] = v
	}
	return map[string]any{"name": name, "type": "ftp", "config": cfg}
}

func TestFTPVolumeEncryptionRedactionAndConnection(t *testing.T) {
	e := newTestEnv(t)
	admin, state := e.setupAdmin()
	orgID := fieldStr(state, "current_organization_id")
	const secret = "super-secret-ftp-password"
	root := t.TempDir()
	srv := testutil.StartFTPServer(t, root, "backup", secret)
	dbPath := filepath.Join(e.dir, "test.db")

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		ftpVolumePayload("FTP Backups", srv, "/backups", map[string]any{"password": secret, "ssl": true, "passive": false}), xhr())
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
	if fieldStr(cfg, "port") != itoa(int64(srv.Port)) || fieldStr(cfg, "timeout") != "90" || fieldStr(cfg, "root") != "/backups" {
		t.Fatalf("unexpected FTP config normalization: %v", cfg)
	}
	if cfg["ssl"] != true || cfg["passive"] != false {
		t.Fatalf("ssl/passive booleans not normalized: %v", cfg)
	}
	rawCfg := rawVolumeConfig(t, dbPath, volID)
	if encrypted, _ := rawCfg["password"].(string); encrypted == "" || strings.Contains(encrypted, secret) {
		t.Fatalf("password should be encrypted at rest, got %q", encrypted)
	}
	stored, err := e.st.GetVolume(orgID, volID)
	if err != nil || stored.Config["password"] != secret {
		t.Fatalf("stored password did not decrypt: err=%v cfg=%v", err, stored)
	}

	// Point back to a plain server so the connection test succeeds.
	st, raw, _ = e.do(admin, http.MethodPut, "/api/v1/volumes/"+volID,
		ftpVolumePayload("FTP Backups", srv, "/backups", map[string]any{"password": "", "ssl": false, "passive": true}), xhr())
	requireStatus(t, st, http.StatusOK, raw)
	stored, err = e.st.GetVolume(orgID, volID)
	if err != nil || stored.Config["password"] != secret {
		t.Fatalf("blank update should retain stored password, err=%v cfg=%v", err, stored)
	}

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes/"+volID+"/test", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	if decodeObj(t, raw)["success"] != true {
		t.Fatalf("FTP test connection should succeed: %s", raw)
	}
	if leftovers := sftpProbeLeftovers(t, root); len(leftovers) != 0 {
		t.Fatalf("probe files left behind: %v", leftovers)
	}

	// Wrong password fails clearly without leaking secrets.
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/volumes",
		ftpVolumePayload("Wrong FTP", srv, "/", map[string]any{"password": "wrong-secret-value"}), xhr())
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

func TestFTPVolumeValidation(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	base := func() map[string]any {
		return map[string]any{"host": "ftp.example.com", "username": "backup", "password": "secret"}
	}
	cases := []struct {
		name   string
		config map[string]any
	}{
		{"missing host", func() map[string]any { c := base(); delete(c, "host"); return c }()},
		{"bad host chars", func() map[string]any { c := base(); c["host"] = "bad host"; return c }()},
		{"missing username", func() map[string]any { c := base(); delete(c, "username"); return c }()},
		{"missing password", func() map[string]any { c := base(); delete(c, "password"); return c }()},
		{"port zero", func() map[string]any { c := base(); c["port"] = 0; return c }()},
		{"port too high", func() map[string]any { c := base(); c["port"] = 70000; return c }()},
		{"timeout zero", func() map[string]any { c := base(); c["timeout"] = 0; return c }()},
		{"root traversal", func() map[string]any { c := base(); c["root"] = "/backups/../escape"; return c }()},
		{"bad ssl", func() map[string]any { c := base(); c["ssl"] = "maybe"; return c }()},
		{"bad passive", func() map[string]any { c := base(); c["passive"] = 123; return c }()},
	}
	for _, tc := range cases {
		st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
			"name": tc.name, "type": "ftp", "config": tc.config,
		}, xhr())
		requireStatus(t, st, http.StatusUnprocessableEntity, raw)
	}

	// Defaults are normalized.
	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes", map[string]any{
		"name": "Defaults", "type": "ftp", "config": base(),
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	cfg := fieldObj(t, fieldObj(t, decodeObj(t, raw), "volume"), "config")
	if fieldStr(cfg, "port") != "21" || fieldStr(cfg, "timeout") != "90" || fieldStr(cfg, "root") != "/" {
		t.Fatalf("unexpected FTP defaults: %v", cfg)
	}
	if cfg["ssl"] != false || cfg["passive"] != true {
		t.Fatalf("unexpected FTP boolean defaults: %v", cfg)
	}
}

func TestFTPBackupRestoreVerifyAndDelete(t *testing.T) {
	e := newTestEnv(t)
	admin, _ := e.setupAdmin()
	const secret = "backup-secret-ftp-password"
	root := t.TempDir()
	srv := testutil.StartFTPServer(t, root, "backup", secret)

	st, raw, _ := e.do(admin, http.MethodPost, "/api/v1/volumes",
		ftpVolumePayload("FTP Backups", srv, "/backups", map[string]any{"password": secret}), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	volID := fieldStr(fieldObj(t, decodeObj(t, raw), "volume"), "id")

	dbPath := filepath.Join(e.dir, "ftp-sample.db")
	createSQLiteDB(t, dbPath)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/servers",
		sqliteServerPayload("FTP SQLite", dbPath, volID, ""), xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	srvInfo := fieldObj(t, decodeObj(t, raw), "server")
	srvID := fieldStr(srvInfo, "id")
	backupID := fieldStr(fieldObj(t, srvInfo, "backup"), "id")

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
	snapID := fieldStr(snaps[0].(map[string]any), "id")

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
	if err != nil || storedFile == "" || !strings.Contains(filepath.ToSlash(storedFile), "/backups/") {
		t.Fatalf("expected archive under FTP root/backups, err=%v file=%q", err, storedFile)
	}
	stored, err := os.ReadFile(storedFile)
	if err != nil || len(stored) < 2 || stored[0] != 0x1f || stored[1] != 0x8b {
		t.Fatalf("stored archive is not gzip (err=%v len=%d)", err, len(stored))
	}

	st, raw, _ = e.do(admin, http.MethodGet, "/api/v1/snapshots/"+snapID+"/download", nil, nil)
	requireStatus(t, st, http.StatusOK, raw)
	if string(raw) != string(stored) {
		t.Fatalf("downloaded archive differs from FTP file")
	}

	execSQLite(t, dbPath, `DROP TABLE notes`)
	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/"+snapID+"/restore", map[string]any{
		"target_server_id":     srvID,
		"target_database_name": dbPath,
	}, xhr())
	requireStatus(t, st, http.StatusCreated, raw)
	restoreJobID := fieldStr(fieldObj(t, decodeObj(t, raw), "job"), "id")
	e.waitJob(admin, restoreJobID, model.JobCompleted)
	if got := querySQLiteInt(t, dbPath, `SELECT COUNT(*) FROM notes`); got != 1 {
		t.Fatalf("restore from FTP did not restore data: count=%d", got)
	}

	st, raw, _ = e.do(admin, http.MethodPost, "/api/v1/snapshots/verify", map[string]any{}, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	result := fieldObj(t, decodeObj(t, raw), "result")
	if fieldInt(result, "files") != 1 || fieldInt(result, "missing_files") != 0 {
		t.Fatalf("unexpected verify result: %v", result)
	}

	st, raw, _ = e.do(admin, http.MethodDelete, "/api/v1/snapshots/"+snapID, nil, xhr())
	requireStatus(t, st, http.StatusOK, raw)
	e.waitSnapshotDeleted(admin, snapID)
	if _, err := os.Stat(storedFile); !os.IsNotExist(err) {
		t.Fatalf("snapshot delete left FTP file: %v", err)
	}
}
