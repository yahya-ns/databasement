package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"databasement/internal/model"
)

type mysqlProvider struct{}

var mysqlExcludedDatabases = map[string]bool{
	"information_schema": true,
	"performance_schema": true,
	"mysql":              true,
	"sys":                true,
}

// resolve selects a dump binary and matching client binary. The Oracle MySQL
// flavor takes different SSL option spellings than MariaDB's client.
func (mysqlProvider) resolve(e *Engine) (dumpBin, clientBin string, mysqlFlavor bool, err error) {
	dumpBin, err = findClient(e, "DATABASEMENT_MYSQLDUMP", "mariadb-dump", "mysqldump")
	if err != nil {
		return "", "", false, err
	}
	mysqlFlavor = strings.HasPrefix(strings.ToLower(filepath.Base(dumpBin)), "mysql")
	if mysqlFlavor {
		clientBin, err = findClient(e, "DATABASEMENT_MYSQL_CLIENT", "mysql", "mariadb")
	} else {
		clientBin, err = findClient(e, "DATABASEMENT_MYSQL_CLIENT", "mariadb", "mysql")
	}
	if err != nil {
		return "", "", false, err
	}
	return dumpBin, clientBin, mysqlFlavor, nil
}

func mysqlBaseArgs(sc ServerConfig) []string {
	if strings.HasPrefix(sc.Host, "/") {
		return []string{"--host=localhost", "--socket=" + sc.Host}
	}
	return []string{"--host=" + sc.Host, "--port=" + strconv.Itoa(sc.PortOr(3306))}
}

func mysqlSSLArgs(ssl, mysqlFlavor bool) []string {
	if mysqlFlavor {
		if ssl {
			return []string{"--ssl-mode=REQUIRED"}
		}
		return []string{"--ssl-mode=DISABLED"}
	}
	if ssl {
		return []string{"--ssl", "--ssl-verify-server-cert=0"}
	}
	return []string{"--skip_ssl"}
}

func mysqlEnv(sc ServerConfig) []string {
	return []string{"MYSQL_PWD=" + sc.Password}
}

func (mysqlProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	dumpBin, _, mysqlFlavor, err := (mysqlProvider{}).resolve(e)
	if err != nil {
		return err
	}
	if dbName == "" {
		return fmt.Errorf("database name is required")
	}
	args := []string{
		"--single-transaction",
		"--routines",
		"--add-drop-table",
		"--hex-blob",
		"--quote-names",
	}
	args = append(args, mysqlSSLArgs(sc.ExtraBool("ssl_enabled"), mysqlFlavor)...)
	if mysqlFlavor {
		// Oracle's client defaults to taking a global read lock unless told not
		// to; RDS/Aurora refuse that statement.
		args = append(args, "--set-gtid-purged=OFF")
	}
	args = append(args, mysqlBaseArgs(sc)...)
	args = append(args, "--user="+sc.Username)
	args = append(args, splitFlags(sc.ExtraString("dump_flags"))...)
	for _, table := range cfg.ExcludedTables {
		if table = strings.TrimSpace(table); table != "" {
			args = append(args, "--ignore-table="+dbName+"."+table)
		}
	}
	args = append(args, "--", dbName)
	return e.runArgsToFile(ctx, dumpBin, args, mysqlEnv(sc), outFile)
}

func mysqlPrepareSQL(targetDB string, force bool) string {
	create := fmt.Sprintf("CREATE DATABASE IF NOT EXISTS `%s` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci", targetDB)
	if force {
		return fmt.Sprintf("DROP DATABASE IF EXISTS `%s`; %s", targetDB, create)
	}
	return create
}

func (mysqlProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, options model.RestoreOptions, targetDB, inputFile string, log Logger) error {
	_, clientBin, mysqlFlavor, err := (mysqlProvider{}).resolve(e)
	if err != nil {
		return err
	}
	if !model.ValidIdentifier(targetDB) {
		return fmt.Errorf("invalid target database name %q", targetDB)
	}
	sslArgs := mysqlSSLArgs(sc.ExtraBool("ssl_enabled"), mysqlFlavor)
	createSQL := mysqlPrepareSQL(targetDB, options.ForceDatabase)
	if options.ForceDatabase {
		logf(log, "info", "Dropping and recreating target database %s", targetDB)
	}
	createArgs := append([]string{}, mysqlBaseArgs(sc)...)
	createArgs = append(createArgs, "--user="+sc.Username)
	createArgs = append(createArgs, sslArgs...)
	createArgs = append(createArgs, "-e", createSQL)
	if _, err := e.output(ctx, clientBin, createArgs, mysqlEnv(sc), nil); err != nil {
		return fmt.Errorf("prepare database: %w", err)
	}

	args := append([]string{}, mysqlBaseArgs(sc)...)
	args = append(args, "--user="+sc.Username)
	args = append(args, sslArgs...)
	args = append(args, "--database="+targetDB)
	return e.runWithInputFile(ctx, clientBin, args, mysqlEnv(sc), inputFile)
}

func (mysqlProvider) listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error) {
	_, clientBin, mysqlFlavor, err := (mysqlProvider{}).resolve(e)
	if err != nil {
		return nil, err
	}
	args := append([]string{}, mysqlBaseArgs(sc)...)
	args = append(args, "--user="+sc.Username)
	args = append(args, mysqlSSLArgs(sc.ExtraBool("ssl_enabled"), mysqlFlavor)...)
	args = append(args, "-N", "-B", "-e", "SHOW DATABASES;")
	out, err := e.output(ctx, clientBin, args, mysqlEnv(sc), nil)
	if err != nil {
		return nil, err
	}
	databases := []string{}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if name == "" || mysqlExcludedDatabases[name] {
			continue
		}
		databases = append(databases, name)
	}
	return databases, nil
}

func (mysqlProvider) test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	_, clientBin, mysqlFlavor, err := (mysqlProvider{}).resolve(e)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	args := append([]string{}, mysqlBaseArgs(sc)...)
	args = append(args, "--user="+sc.Username)
	args = append(args, mysqlSSLArgs(sc.ExtraBool("ssl_enabled"), mysqlFlavor)...)
	args = append(args, "-N", "-B", "-e", "SELECT VERSION();")
	out, err := e.output(ctx, clientBin, args, mysqlEnv(sc), nil)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	version := strings.TrimSpace(out)
	if version == "" {
		return testFailed("unexpected empty response from database server"), nil
	}
	dbms := "MySQL " + version
	if strings.Contains(strings.ToLower(version), "mariadb") {
		dbms = "MariaDB " + version
	}
	return testSucceeded(map[string]string{"dbms": dbms, "version": version, "output": version}), nil
}

func (mysqlProvider) dumpExtension(ServerConfig) string { return "sql" }
