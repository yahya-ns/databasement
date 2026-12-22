package engine

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"

	"databasement/internal/model"
)

type sqliteProvider struct{}

func (sqliteProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	if sc.SSH != nil && sc.SSH.Host != "" {
		return sqliteDumpRemote(ctx, sc, dbName, outFile, log)
	}
	if strings.TrimSpace(dbName) == "" {
		return fmt.Errorf("SQLite database path is required")
	}
	if err := sqliteDumpLocal(ctx, dbName, outFile); err != nil {
		return err
	}
	logf(log, "info", "Backed up SQLite database: %s", dbName)
	return nil
}

func sqliteDumpLocal(ctx context.Context, dbName, outFile string) error {
	info, err := os.Stat(dbName)
	if err != nil {
		return fmt.Errorf("SQLite database file: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("SQLite path is a directory: %s", dbName)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	_ = os.Remove(outFile)
	db, err := sql.Open("sqlite", dbName)
	if err != nil {
		return fmt.Errorf("open SQLite database: %w", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, "PRAGMA busy_timeout = 5000"); err != nil {
		return fmt.Errorf("open SQLite database: %w", err)
	}
	// VACUUM INTO uses SQLite's online backup API and produces a consistent
	// single-file copy even when the source is in WAL mode.
	escaped := strings.ReplaceAll(outFile, "'", "''")
	if _, err := db.ExecContext(ctx, "VACUUM INTO '"+escaped+"'"); err != nil {
		return fmt.Errorf("SQLite dump failed: %w", err)
	}
	if err := db.Close(); err != nil {
		return err
	}
	info, err = os.Stat(outFile)
	if err != nil {
		return fmt.Errorf("SQLite dump did not produce output: %w", err)
	}
	if info.Size() == 0 {
		return fmt.Errorf("SQLite dump produced an empty file")
	}
	return nil
}

func (sqliteProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, _ model.RestoreOptions, targetDB, inputFile string, log Logger) error {
	if sc.SSH != nil && sc.SSH.Host != "" {
		return sqliteRestoreRemote(ctx, sc, targetDB, inputFile, log)
	}
	if strings.TrimSpace(targetDB) == "" {
		return fmt.Errorf("SQLite target path is required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Dir(targetDB)
	if dir != "" && dir != "." {
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			return fmt.Errorf("SQLite target directory does not exist: %s", dir)
		}
	}
	tmp, err := os.CreateTemp(dir, ".databasement-restore-*")
	if err != nil {
		return fmt.Errorf("create temporary SQLite file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = os.Remove(tmpName)
	}
	in, err := os.Open(inputFile)
	if err != nil {
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("open dump file: %w", err)
	}
	if _, err := io.Copy(tmp, in); err != nil {
		_ = in.Close()
		_ = tmp.Close()
		cleanup()
		return fmt.Errorf("copy dump file: %w", err)
	}
	_ = in.Close()
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return err
	}
	// A stale write-ahead log from the previous database would corrupt the
	// restored file, so remove companions before swapping it in.
	_ = os.Remove(targetDB + "-wal")
	_ = os.Remove(targetDB + "-shm")
	_ = os.Remove(targetDB + "-journal")
	if err := os.Rename(tmpName, targetDB); err != nil {
		// Windows cannot rename over an existing file.
		if removeErr := os.Remove(targetDB); removeErr != nil && !os.IsNotExist(removeErr) {
			cleanup()
			return fmt.Errorf("replace SQLite database: %w", err)
		}
		if err := os.Rename(tmpName, targetDB); err != nil {
			cleanup()
			return fmt.Errorf("replace SQLite database: %w", err)
		}
	}
	logf(log, "info", "Restored SQLite database: %s", targetDB)
	return nil
}

func (sqliteProvider) listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error) {
	return filterEmpty(sc.ExtraStringSlice("database_names")), nil
}

func (sqliteProvider) test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	paths := filterEmpty(dbNames)
	if len(paths) == 0 {
		paths = filterEmpty(sc.ExtraStringSlice("database_names"))
	}
	if len(paths) == 0 {
		return testFailed("Database file path is required."), nil
	}
	if sc.SSH != nil && sc.SSH.Host != "" {
		return sqliteTestRemote(ctx, sc, paths), nil
	}
	var failures []string
	var version string
	var totalSize int64
	for _, path := range paths {
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				failures = append(failures, "Database file does not exist: "+path)
			} else {
				failures = append(failures, fmt.Sprintf("Database file error (%s): %v", path, err))
			}
			continue
		}
		if info.IsDir() {
			failures = append(failures, "Path is not a file: "+path)
			continue
		}
		db, err := sql.Open("sqlite", path)
		if err != nil {
			failures = append(failures, fmt.Sprintf("Invalid SQLite database file (%s): %v", path, err))
			continue
		}
		var v string
		var count int
		err = db.QueryRowContext(ctx, "SELECT sqlite_version()").Scan(&v)
		if err == nil {
			err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master").Scan(&count)
		}
		_ = db.Close()
		if err != nil {
			failures = append(failures, fmt.Sprintf("Invalid SQLite database file (%s): %v", path, err))
			continue
		}
		version = v
		totalSize += info.Size()
	}
	if len(failures) > 0 {
		return testFailed(strings.Join(failures, "\n")), nil
	}
	details := map[string]string{
		"dbms":   "SQLite " + version,
		"path":   strings.Join(paths, ", "),
		"output": fmt.Sprintf("SQLite %s (%d bytes)", version, totalSize),
	}
	return testSucceeded(details), nil
}

func (sqliteProvider) dumpExtension(ServerConfig) string { return "db" }
