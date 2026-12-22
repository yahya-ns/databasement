package engine

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"databasement/internal/model"
)

type postgresProvider struct{}

// postgresLegacyClientMajor is the newest client major whose output an older
// server still accepts. pg_dump 17 and 18 write "SET transaction_timeout = 0"
// into every dump, a setting that only exists from PostgreSQL 17 on, so servers
// below 16 are dumped and restored with a client of this major instead.
const postgresLegacyClientMajor = 16

// postgresClientBinDirs lists where versioned PostgreSQL client packages
// install their binaries: Alpine's postgresqlXX-client layout and Debian's
// postgresql-client-XX layout.
var postgresClientBinDirs = []string{
	"/usr/libexec/postgresql%d",
	"/usr/lib/postgresql/%d/bin",
}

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

// postgresClientMajor returns the client major to run against a server of
// serverMajor. Servers with a matching build get their own major; older
// servers get the legacy 16 client so their dump stays restorable into them.
func postgresClientMajor(serverMajor int) int {
	if serverMajor < postgresLegacyClientMajor {
		return postgresLegacyClientMajor
	}
	return serverMajor
}

func postgresVersionedClient(name string, major int) string {
	for _, pattern := range postgresClientBinDirs {
		candidate := filepath.Join(fmt.Sprintf(pattern, major), name)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

// findPostgresClient resolves a PostgreSQL client binary: explicit env
// override first, then the versioned build matching the server major, then the
// client on PATH.
func findPostgresClient(e *Engine, envKey, name string, serverMajor int) (string, error) {
	if override := strings.TrimSpace(os.Getenv(envKey)); override != "" {
		return e.findBinary(override)
	}
	if serverMajor > 0 {
		if path := postgresVersionedClient(name, postgresClientMajor(serverMajor)); path != "" {
			return path, nil
		}
	}
	return e.findBinary(name)
}

func parsePostgresServerMajor(raw string) int {
	value := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), "\r"))
	versionNum, err := strconv.Atoi(value)
	if err != nil || versionNum <= 0 {
		return 0
	}
	return versionNum / 10000
}

// postgresServerMajor probes the server major through psql. On any failure it
// returns 0 so the caller falls back to the client on PATH and the real
// command reports the connection error.
func postgresServerMajor(ctx context.Context, e *Engine, sc ServerConfig) int {
	psql, err := findClient(e, "DATABASEMENT_PSQL", "psql")
	if err != nil {
		return 0
	}
	args := append([]string{}, postgresConnArgs(sc)...)
	args = append(args, "--dbname="+postgresConnectionDatabase(sc), "-t", "-A", "-c", "SHOW server_version_num;")
	out, err := e.output(ctx, psql, args, postgresEnv(sc), nil)
	if err != nil {
		return 0
	}
	return parsePostgresServerMajor(out)
}

func logPostgresLegacyClient(log Logger, binary string, serverMajor int) {
	if serverMajor <= 0 || serverMajor > postgresLegacyClientMajor || strings.ContainsAny(binary, `/\`) {
		return
	}
	logf(log, "warning",
		"No PostgreSQL %d client is installed, so the client on PATH was used against this PostgreSQL %d server. If it is newer, the snapshot will not restore into a server this old.",
		postgresLegacyClientMajor, serverMajor)
}

func (postgresProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	if dbName == "" {
		return fmt.Errorf("database name is required")
	}
	serverMajor := postgresServerMajor(ctx, e, sc)
	pgDump, err := findPostgresClient(e, "DATABASEMENT_PG_DUMP", "pg_dump", serverMajor)
	if err != nil {
		return err
	}
	logPostgresLegacyClient(log, pgDump, serverMajor)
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

func postgresQuoteIdentifier(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// PostgresOwnershipStatements returns the SQL that hands the restored database
// to owner, and for a portable dump the role the restore should run as.
func PostgresOwnershipStatements(schemaName, owner string, preservesPrivileges bool) []string {
	out := []string{"ALTER DATABASE " + postgresQuoteIdentifier(schemaName) + " OWNER TO " + postgresQuoteIdentifier(owner)}
	if !preservesPrivileges {
		out = append(out, "SET ROLE "+postgresQuoteIdentifier(owner))
	}
	return out
}

func postgresRoleMembershipHint(errText, owner, connectionUser string) string {
	if !strings.Contains(errText, "must be able to SET ROLE") && !strings.Contains(errText, "must be member of role") {
		return ""
	}
	return fmt.Sprintf(". Grant the owner role to the user Databasement connects as: GRANT %s TO %s;",
		postgresQuoteIdentifier(owner), postgresQuoteIdentifier(connectionUser))
}

// postgresRestoreArgs builds the pg_restore or psql arguments for a restore.
func postgresRestoreArgs(sc ServerConfig, format string, options model.RestoreOptions, preservesPrivileges bool, targetDB, inputFile string) []string {
	if format == "custom" {
		opts := []string{"--clean", "--if-exists", "--no-owner", "--no-privileges"}
		if preservesPrivileges {
			opts = []string{"--clean", "--if-exists"}
		}
		if options.ParallelRestore {
			opts = append(opts, "--jobs=4")
		}
		args := append([]string{}, opts...)
		args = append(args, postgresConnArgs(sc)...)
		if options.OwnerUser != "" && !preservesPrivileges {
			args = append(args, "--role="+postgresQuoteIdentifier(options.OwnerUser))
		}
		args = append(args, "--dbname="+targetDB, inputFile)
		return args
	}
	args := append([]string{}, postgresConnArgs(sc)...)
	args = append(args, "--set=ON_ERROR_STOP=1")
	if options.OwnerUser != "" && !preservesPrivileges {
		args = append(args, "-c", "SET ROLE "+postgresQuoteIdentifier(options.OwnerUser))
	}
	args = append(args, "--dbname="+targetDB, "-f", inputFile)
	return args
}

func (postgresProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, options model.RestoreOptions, targetDB, inputFile string, log Logger) error {
	serverMajor := postgresServerMajor(ctx, e, sc)
	psql, err := findPostgresClient(e, "DATABASEMENT_PSQL", "psql", serverMajor)
	if err != nil {
		return err
	}
	if !model.ValidIdentifier(targetDB) {
		return fmt.Errorf("invalid target database name %q", targetDB)
	}
	env := postgresEnv(sc)
	connDB := postgresConnectionDatabase(sc)
	if options.ForceDatabase && targetDB == connDB {
		return fmt.Errorf("cannot recreate database %q: it is also the connection database this server connects through; point the connection database at another database or restore without database recreation", targetDB)
	}

	adminArgs := func(query string) []string {
		args := append([]string{}, postgresConnArgs(sc)...)
		args = append(args, "--dbname="+connDB, "-t", "-A", "-c", query)
		return args
	}
	quotedDB := "'" + strings.ReplaceAll(targetDB, "'", "''") + "'"
	quotedIdent := postgresQuoteIdentifier(targetDB)
	existsOut, err := e.output(ctx, psql, adminArgs("SELECT 1 FROM pg_database WHERE datname = "+quotedDB), env, nil)
	if err != nil {
		return fmt.Errorf("check target database: %w", err)
	}
	if strings.TrimSpace(existsOut) != "" {
		terminateSQL := fmt.Sprintf("SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = %s AND pid <> pg_backend_pid()", quotedDB)
		if _, err := e.output(ctx, psql, adminArgs(terminateSQL), env, nil); err != nil {
			return fmt.Errorf("terminate target connections: %w", err)
		}
		if options.ForceDatabase {
			logf(log, "info", "Dropping and recreating target database %s", targetDB)
			if _, err := e.output(ctx, psql, adminArgs("DROP DATABASE IF EXISTS "+quotedIdent), env, nil); err != nil {
				return fmt.Errorf("drop target database: %w", err)
			}
			if _, err := e.output(ctx, psql, adminArgs("CREATE DATABASE "+quotedIdent), env, nil); err != nil {
				return fmt.Errorf("create target database: %w", err)
			}
		}
	} else {
		if _, err := e.output(ctx, psql, adminArgs("CREATE DATABASE "+quotedIdent), env, nil); err != nil {
			return fmt.Errorf("create target database: %w", err)
		}
	}

	preservesPrivileges := snap != nil && snap.DumpPrivileges
	if options.OwnerUser != "" {
		stmt := PostgresOwnershipStatements(targetDB, options.OwnerUser, preservesPrivileges)[0]
		logf(log, "info", "Transferring ownership of database %s to user %s", targetDB, options.OwnerUser)
		if _, err := e.output(ctx, psql, adminArgs(stmt), env, nil); err != nil {
			return fmt.Errorf("transfer ownership: %w%s", err, postgresRoleMembershipHint(err.Error(), options.OwnerUser, sc.Username))
		}
		if preservesPrivileges {
			logf(log, "info", "Snapshot carries its own ownership information, leaving the owners of the restored objects untouched")
		}
	}

	format := "plain"
	if snap != nil && strings.EqualFold(strings.TrimSpace(snap.DumpFormat), "custom") {
		format = "custom"
	}
	args := postgresRestoreArgs(sc, format, options, preservesPrivileges, targetDB, inputFile)
	if format == "custom" {
		pgRestore, err := findPostgresClient(e, "DATABASEMENT_PG_RESTORE", "pg_restore", serverMajor)
		if err != nil {
			return err
		}
		logPostgresLegacyClient(log, pgRestore, serverMajor)
		return e.run(ctx, pgRestore, args, env, nil, nil)
	}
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
