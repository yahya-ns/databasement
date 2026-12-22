package engine

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"databasement/internal/testutil"
)

func TestRemoteSQLitePathValidation(t *testing.T) {
	bad := []string{
		"",
		"   ",
		"-/etc/passwd",
		"/data/app\x00.db",
		`C:\data\app.db`,
		"/data/../etc/passwd",
		"data/../../secret.db",
	}
	for _, raw := range bad {
		if _, err := validateRemoteSQLitePath(raw); err == nil {
			t.Fatalf("validateRemoteSQLitePath(%q) should fail", raw)
		}
	}
	good := []string{"/var/lib/app/app.db", "/data/app..db", "relative/app.db"}
	for _, raw := range good {
		if got, err := validateRemoteSQLitePath(raw); err != nil || got != raw {
			t.Fatalf("validateRemoteSQLitePath(%q) = %q, %v", raw, got, err)
		}
	}
}

func seedRemoteSQLite(t *testing.T, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT); INSERT INTO notes (body) VALUES ('hello')`); err != nil {
		t.Fatalf("seed sqlite: %v", err)
	}
}

func sqliteCount(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM notes`).Scan(&n); err != nil {
		t.Fatalf("query sqlite: %v", err)
	}
	return n
}

func remoteSQLiteServer(srv *testutil.SFTPServer, password string) ServerConfig {
	return ServerConfig{
		ID:   "srv-remote",
		Name: "Remote SQLite",
		Type: "sqlite",
		SSH: &SSHConfig{
			Host:     srv.Host,
			Port:     srv.Port,
			Username: srv.Username,
			Password: password,
		},
	}
}

func assertNoSQLiteTempFiles(t *testing.T, roots ...string) {
	t.Helper()
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			name := d.Name()
			if name == "sftp_download.db" || strings.HasPrefix(name, "sftp_download.db-") || strings.HasSuffix(name, ".part") {
				t.Fatalf("leftover temp file: %s", path)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", root, err)
		}
	}
}

func TestRemoteSQLiteBackupRestoreOverSFTP(t *testing.T) {
	root := t.TempDir()
	const secret = "sqlite-sftp-password"
	srv := testutil.StartSFTPServer(t, root, "sqlite", secret)
	dbPath := filepath.Join(root, "data", "app.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	seedRemoteSQLite(t, dbPath)
	remotePath := testutil.SFTPPathForLocal(dbPath)
	sc := remoteSQLiteServer(srv, secret)
	volumeDir := t.TempDir()
	workRoot := t.TempDir()
	e := &Engine{WorkRoot: workRoot}
	vol := VolumeConfig{ID: "vol-1", Name: "Local", Type: "local", Config: map[string]any{"path": volumeDir}}

	wo := &WorkOrder{
		Kind:         "backup",
		DatabaseName: remotePath,
		Server:       sc,
		Backup:       BackupConfig{CompressionType: "gzip", DatabaseSelectionMode: "all"},
		Volumes:      []VolumeConfig{vol},
	}
	result, err := e.Backup(context.Background(), wo, nil)
	if err != nil {
		t.Fatalf("remote SQLite backup failed: %v", err)
	}
	if result.DatabaseName != remotePath {
		t.Fatalf("database name = %q, want %q", result.DatabaseName, remotePath)
	}
	if entries, err := os.ReadDir(workRoot); err != nil || len(entries) != 0 {
		t.Fatalf("work root not cleaned after backup: entries=%v err=%v", entries, err)
	}
	assertNoSQLiteTempFiles(t, root, volumeDir)

	// Simulate data loss and a stale WAL file on the remote database.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(`DROP TABLE notes`); err != nil {
		t.Fatalf("drop table: %v", err)
	}
	_ = db.Close()
	if err := os.WriteFile(dbPath+"-wal", []byte("stale-wal"), 0o600); err != nil {
		t.Fatalf("write stale wal: %v", err)
	}

	snap := &SnapshotRef{
		Filename:        result.Filename,
		CompressionType: result.CompressionType,
		DatabaseType:    result.DatabaseType,
		DatabaseName:    remotePath,
		Volume:          vol,
	}
	restoreWO := &WorkOrder{Kind: "restore", Snapshot: snap, TargetServer: &sc, TargetDatabaseName: remotePath}
	if err := e.Restore(context.Background(), restoreWO, nil); err != nil {
		t.Fatalf("remote SQLite restore failed: %v", err)
	}
	if got := sqliteCount(t, dbPath); got != 1 {
		t.Fatalf("restored row count = %d, want 1", got)
	}
	if _, err := os.Stat(dbPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("stale WAL was not removed: %v", err)
	}
	if entries, err := os.ReadDir(workRoot); err != nil || len(entries) != 0 {
		t.Fatalf("work root not cleaned after restore: entries=%v err=%v", entries, err)
	}
	assertNoSQLiteTempFiles(t, root, volumeDir)
}

func TestRemoteSQLiteTestConnectionAndWALBackup(t *testing.T) {
	root := t.TempDir()
	const secret = "sqlite-sftp-password"
	srv := testutil.StartSFTPServer(t, root, "sqlite", secret)
	sc := remoteSQLiteServer(srv, secret)
	dbPath := filepath.Join(root, "app.db")
	remotePath := testutil.SFTPPathForLocal(dbPath)
	seedRemoteSQLite(t, dbPath)
	ctx := context.Background()

	// Connection test succeeds for an existing remote file.
	res, err := sqliteProvider{}.test(ctx, New(), sc, []string{remotePath}, nil)
	if err != nil || !res.Success {
		t.Fatalf("remote SQLite connection test failed: res=%+v err=%v", res, err)
	}
	if res.Details["dbms"] != "SQLite (remote)" || res.Details["path"] != remotePath {
		t.Fatalf("unexpected connection details: %+v", res.Details)
	}

	// Missing file and traversal paths fail clearly.
	res, _ = sqliteProvider{}.test(ctx, New(), sc, []string{remotePath + ".missing"}, nil)
	if res.Success || !strings.Contains(res.Message, "Remote file does not exist") {
		t.Fatalf("missing file should fail clearly: %+v", res)
	}
	res, _ = sqliteProvider{}.test(ctx, New(), sc, []string{"/data/../etc/passwd"}, nil)
	if res.Success || !strings.Contains(res.Message, "path traversal") {
		t.Fatalf("path traversal should fail clearly: %+v", res)
	}

	// A WAL-mode database includes uncheckpointed rows in the dump.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		t.Fatalf("enable WAL: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO notes (body) VALUES ('from-wal')`); err != nil {
		t.Fatalf("insert WAL row: %v", err)
	}
	defer db.Close()
	if _, err := os.Stat(dbPath + "-wal"); err != nil {
		t.Fatalf("expected WAL file: %v", err)
	}
	outDir := t.TempDir()
	outFile := filepath.Join(outDir, "dump.db")
	entries, log := captureLogs()
	if err := (sqliteProvider{}).dump(ctx, New(), sc, BackupConfig{}, remotePath, outFile, log); err != nil {
		_ = db.Close()
		t.Fatalf("remote SQLite WAL dump failed: %v", err)
	}
	if !logHasMessageContaining(*entries, "warning", "WAL files") {
		t.Fatalf("expected WAL warning log, got %+v", *entries)
	}
	_ = db.Close()
	if got := sqliteCount(t, outFile); got != 2 {
		t.Fatalf("WAL dump row count = %d, want 2", got)
	}
	assertNoSQLiteTempFiles(t, outDir)
}
