package engine

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"databasement/internal/model"
)

type mssqlProvider struct{}

var mssqlExcludedDatabases = map[string]bool{
	"master": true,
	"tempdb": true,
	"model":  true,
	"msdb":   true,
}

func mssqlServerName(sc ServerConfig) string {
	return sc.Host + "," + strconv.Itoa(sc.PortOr(1433))
}

func mssqlSQLCmd(e *Engine) (string, error) {
	return findClient(e, "DATABASEMENT_SQLCMD", "sqlcmd", "sqlcmd.exe",
		`C:\Program Files\Microsoft SQL Server\Client SDK\ODBC\170\Tools\Binn\SQLCMD.EXE`,
		"/opt/mssql-tools18/bin/sqlcmd", "/opt/mssql-tools/bin/sqlcmd")
}

func mssqlSQLPackage(e *Engine) (string, error) {
	return findClient(e, "DATABASEMENT_SQLPACKAGE", "sqlpackage", "sqlpackage.exe")
}

func mssqlSQLCmdArgs(sc ServerConfig, database, query string, extra ...string) []string {
	args := []string{
		"-S", mssqlServerName(sc),
		"-U", sc.Username,
		"-P", sc.Password,
		"-d", database,
		"-C",
		"-b",
	}
	args = append(args, extra...)
	args = append(args, "-Q", query)
	return args
}

func mssqlDropDatabaseIfExistsSQL(name string) string {
	bracketed := "[" + strings.ReplaceAll(name, "]", "]]") + "]"
	quoted := "'" + strings.ReplaceAll(name, "'", "''") + "'"
	return "IF DB_ID(" + quoted + ") IS NOT NULL BEGIN " +
		"ALTER DATABASE " + bracketed + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; " +
		"DROP DATABASE " + bracketed + "; END"
}

func (mssqlProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	sqlpackage, err := mssqlSQLPackage(e)
	if err != nil {
		return err
	}
	if dbName == "" {
		return fmt.Errorf("database name is required")
	}
	_ = os.Remove(outFile)
	args := []string{
		"/Action:Extract",
		"/TargetFile:" + outFile,
		"/SourceServerName:" + mssqlServerName(sc),
		"/SourceDatabaseName:" + dbName,
		"/SourceUser:" + sc.Username,
		"/SourcePassword:" + sc.Password,
		"/SourceTrustServerCertificate:True",
		"/SourceEncryptConnection:True",
		"/p:ExtractAllTableData=True",
		"/p:ExtractReferencedServerScopedElements=False",
		"/p:IgnoreUserLoginMappings=True",
		"/p:IgnorePermissions=True",
	}
	args = append(args, splitFlags(sc.ExtraString("dump_flags"))...)
	if err := e.run(ctx, sqlpackage, args, nil, nil, nil); err != nil {
		return err
	}
	info, err := os.Stat(outFile)
	if err != nil {
		return fmt.Errorf("sqlpackage did not produce a dump: %w", err)
	}
	if info.Size() == 0 {
		_ = os.Remove(outFile)
		return fmt.Errorf("sqlpackage produced an empty dump")
	}
	return nil
}

func (mssqlProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, _ model.RestoreOptions, targetDB, inputFile string, log Logger) error {
	sqlpackage, err := mssqlSQLPackage(e)
	if err != nil {
		return err
	}
	sqlcmd, err := mssqlSQLCmd(e)
	if err != nil {
		return err
	}
	if targetDB == "" {
		return fmt.Errorf("target database name is required")
	}
	dropSQL := mssqlDropDatabaseIfExistsSQL(targetDB)
	logf(log, "info", "Dropping target database %s before restore", targetDB)
	if _, err := e.output(ctx, sqlcmd, mssqlSQLCmdArgs(sc, "master", dropSQL), nil, nil); err != nil {
		return fmt.Errorf("prepare target database: %w", err)
	}
	args := []string{
		"/Action:Publish",
		"/SourceFile:" + inputFile,
		"/TargetServerName:" + mssqlServerName(sc),
		"/TargetDatabaseName:" + targetDB,
		"/TargetUser:" + sc.Username,
		"/TargetPassword:" + sc.Password,
		"/TargetTrustServerCertificate:True",
		"/TargetEncryptConnection:True",
	}
	return e.run(ctx, sqlpackage, args, nil, nil, nil)
}

func (mssqlProvider) listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error) {
	sqlcmd, err := mssqlSQLCmd(e)
	if err != nil {
		return nil, err
	}
	query := "SET NOCOUNT ON; SELECT name FROM sys.databases ORDER BY name"
	out, err := e.output(ctx, sqlcmd, mssqlSQLCmdArgs(sc, "master", query, "-h", "-1", "-W"), nil, nil)
	if err != nil {
		return nil, err
	}
	databases := []string{}
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if name == "" || mssqlExcludedDatabases[name] {
			continue
		}
		databases = append(databases, name)
	}
	return databases, nil
}

func (mssqlProvider) test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	sqlcmd, err := mssqlSQLCmd(e)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	database := "master"
	if len(dbNames) > 0 && strings.TrimSpace(dbNames[0]) != "" {
		database = strings.TrimSpace(dbNames[0])
	}
	out, err := e.output(ctx, sqlcmd, mssqlSQLCmdArgs(sc, database, "SET NOCOUNT ON; SELECT @@VERSION", "-h", "-1", "-W"), nil, nil)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	trimmed := strings.TrimSpace(out)
	if trimmed == "" {
		return testFailed("unexpected empty response from database server"), nil
	}
	firstLine := trimmed
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		firstLine = strings.TrimSpace(trimmed[:idx])
	}
	return testSucceeded(map[string]string{"dbms": firstLine, "output": trimmed}), nil
}

func (mssqlProvider) dumpExtension(ServerConfig) string { return "dacpac" }
