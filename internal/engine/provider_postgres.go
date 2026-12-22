package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"databasement/internal/model"
)

type postgresProvider struct{}

var postgresExcludedDatabases = map[string]bool{
	"rdsadmin":          true,
	"azure_maintenance": true,
	"azure_sys":         true,
}

func postgresEnv(sc ServerConfig) []string {
	env := []string{"PGPASSWORD=" + sc.Password}
	if sc.ExtraBool("ssl_enabled") {
		env = append(env, "PGSSLMODE=require")
	}
	return env
}

func postgresConnArgs(sc ServerConfig) []string {
	return []string{
		"--host=" + sc.Host,
		"--port=" + strconv.Itoa(sc.PortOr(5432)),
		"--username=" + sc.Username,
		"--no-password",
	}
}

func postgresConnectionDatabase(sc ServerConfig) string {
	db := strings.TrimSpace(sc.ExtraString("connection_database"))
	if db == "" {
		return "postgres"
	}
	return db
}

func postgresDumpFormat(sc ServerConfig) string {
	if strings.EqualFold(strings.TrimSpace(sc.ExtraString("dump_format")), "custom") {
		return "custom"
	}
	return "plain"
}

func (postgresProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	pgDump, err := findClient(e, "DATABASEMENT_PG_DUMP", "pg_dump")
	if err != nil {
		return err
	}
	if dbName == "" {
		return fmt.Errorf("database name is required")
	}
	opts := []string{"--clean", "--if-exists", "--no-owner", "--no-privileges", "--quote-all-identifiers"}
	if sc.ExtraBool("dump_privileges") {
		filtered := opts[:0]
		for _, opt := range opts {
			if opt == "--no-owner" || opt == "--no-privileges" {
				continue
			}
			filtered = append(filtered, opt)
		}
		opts = filtered
	}
	if postgresDumpFormat(sc) == "custom" {
		opts = append(opts, "--format=custom")
	}
	args := append([]string{}, opts...)
	args = append(args, postgresConnArgs(sc)...)
	args = append(args, splitFlags(sc.ExtraString("dump_flags"))...)
	for _, table := range cfg.ExcludedTables {
		if table = strings.TrimSpace(table); table != "" {
			args = append(args, `--exclude-table-and-children="`+table+`"`)
		}
	}
	args = append(args, "--dbname="+dbName)
	return e.runArgsToFile(ctx, pgDump, args, postgresEnv(sc), outFile)
}

func (postgresProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, targetDB, inputFile string, log Logger) error {
	psql, err := findClient(e, "DATABASEMENT_PSQL", "psql")
	if err != nil {
		return err
	}
	if !model.ValidIdentifier(targetDB) {
		return fmt.Errorf("invalid target database name %q", targetDB)
	}
	env := postgresEnv(sc)
	connDB := postgresConnectionDatabase(sc)

	// Ensure the target database exists and is free of active sessions before
	// replaying the dump.
	adminArgs := func(query string) []string {
		args := append([]string{}, postgresConnArgs(sc)...)
		args = append(args, "--dbname="+connDB, "-t", "-A", "-c", query)
		return args
	}
	quotedDB := "'" + strings.ReplaceAll(targetDB, "'", "''") + "'"
	existsOut, err := e.output(ctx, psql, adminArgs("SELECT 1 FROM pg_database WHERE datname = "+quotedDB), env, nil)
	if err != nil {
		return fmt.Errorf("check target database: %w", err)
	}
	if strings.TrimSpace(existsOut) != "" {
		terminateSQL := fmt.Sprintf("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = %s AND pid <> pg_backend_pid()", quotedDB)
		if _, err := e.output(ctx, psql, adminArgs(terminateSQL), env, nil); err != nil {
			return fmt.Errorf("terminate target connections: %w", err)
		}
	} else {
		createSQL := `CREATE DATABASE "` + strings.ReplaceAll(targetDB, `"`, `""`) + `"`
		createArgs := append([]string{}, postgresConnArgs(sc)...)
		createArgs = append(createArgs, "--dbname="+connDB, "-c", createSQL)
		if _, err := e.output(ctx, psql, createArgs, env, nil); err != nil {
			return fmt.Errorf("create target database: %w", err)
		}
	}

	format := "plain"
	if snap != nil && strings.EqualFold(strings.TrimSpace(snap.DumpFormat), "custom") {
		format = "custom"
	}
	if format == "custom" {
		pgRestore, err := findClient(e, "DATABASEMENT_PG_RESTORE", "pg_restore")
		if err != nil {
			return err
		}
		opts := []string{"--clean", "--if-exists", "--no-owner", "--no-privileges"}
		if sc.ExtraBool("dump_privileges") {
			opts = []string{"--clean", "--if-exists"}
		}
		args := append([]string{}, opts...)
		args = append(args, postgresConnArgs(sc)...)
		args = append(args, "--dbname="+targetDB, inputFile)
		return e.run(ctx, pgRestore, args, env, nil, nil)
	}
	args := append([]string{}, postgresConnArgs(sc)...)
	args = append(args, "--set=ON_ERROR_STOP=1", "--dbname="+targetDB, "-f", inputFile)
	return e.run(ctx, psql, args, env, nil, nil)
}

func (postgresProvider) listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error) {
	psql, err := findClient(e, "DATABASEMENT_PSQL", "psql")
	if err != nil {
		return nil, err
	}
	args := append([]string{}, postgresConnArgs(sc)...)
	args = append(args, "--dbname="+postgresConnectionDatabase(sc), "-t", "-A",
		"-c", "SELECT datname FROM pg_database WHERE datistemplate = false")
	out, err := e.output(ctx, psql, args, postgresEnv(sc), nil)
	if err != nil {
		return nil, err
	}
	databases := []string{}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if name == "" || postgresExcludedDatabases[name] {
			continue
		}
		databases = append(databases, name)
	}
	return databases, nil
}

func (postgresProvider) test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	psql, err := findClient(e, "DATABASEMENT_PSQL", "psql")
	if err != nil {
		return testFailed(err.Error()), nil
	}
	args := append([]string{}, postgresConnArgs(sc)...)
	args = append(args, "--dbname="+postgresConnectionDatabase(sc), "-t", "-A", "-c", "SELECT version();")
	out, err := e.output(ctx, psql, args, postgresEnv(sc), nil)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	version := strings.TrimSpace(out)
	if version == "" {
		return testFailed("unexpected empty response from database server"), nil
	}
	return testSucceeded(map[string]string{"dbms": version, "output": version}), nil
}

func (postgresProvider) dumpExtension(sc ServerConfig) string {
	if postgresDumpFormat(sc) == "custom" {
		return "dump"
	}
	return "sql"
}
