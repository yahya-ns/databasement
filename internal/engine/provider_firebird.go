package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"databasement/internal/model"
)

type firebirdProvider struct{}

func firebirdTarget(sc ServerConfig, database string) string {
	if strings.TrimSpace(sc.Host) == "" {
		return database
	}
	return sc.Host + "/" + strconv.Itoa(sc.PortOr(3050)) + ":" + database
}

func firebirdAuthArgs(sc ServerConfig) []string {
	return []string{"-user", sc.Username, "-password", sc.Password}
}

func (firebirdProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	gbak, err := findClient(e, "DATABASEMENT_GBAK", "gbak")
	if err != nil {
		return err
	}
	if strings.TrimSpace(dbName) == "" {
		return fmt.Errorf("Firebird database path is required")
	}
	args := []string{"-b", "-g"}
	args = append(args, firebirdAuthArgs(sc)...)
	args = append(args, firebirdTarget(sc, dbName), "stdout")
	return e.runArgsToFile(ctx, gbak, args, nil, outFile)
}

func (firebirdProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, _ model.RestoreOptions, targetDB, inputFile string, log Logger) error {
	gbak, err := findClient(e, "DATABASEMENT_GBAK", "gbak")
	if err != nil {
		return err
	}
	if strings.TrimSpace(targetDB) == "" {
		return fmt.Errorf("Firebird target database path is required")
	}
	args := []string{"-rep"}
	args = append(args, firebirdAuthArgs(sc)...)
	args = append(args, inputFile, firebirdTarget(sc, targetDB))
	return e.run(ctx, gbak, args, nil, nil, nil)
}

func (firebirdProvider) listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error) {
	return filterEmpty(sc.ExtraStringSlice("database_names")), nil
}

func (firebirdProvider) test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	isql, err := findClient(e, "DATABASEMENT_ISQL", "isql")
	if err != nil {
		return testFailed(err.Error()), nil
	}
	names := filterEmpty(dbNames)
	if len(names) == 0 {
		names = filterEmpty(sc.ExtraStringSlice("database_names"))
	}
	if len(names) == 0 {
		return testFailed("Firebird database path is required."), nil
	}
	args := []string{"-b"}
	args = append(args, firebirdAuthArgs(sc)...)
	args = append(args, firebirdTarget(sc, names[0]))
	out, err := e.output(ctx, isql, args, nil, strings.NewReader("SELECT 1 FROM RDB$DATABASE;\n"))
	if err != nil {
		return testFailed(err.Error()), nil
	}
	return testSucceeded(map[string]string{"dbms": "Firebird", "output": strings.TrimSpace(out)}), nil
}

func (firebirdProvider) dumpExtension(ServerConfig) string { return "fbk" }
