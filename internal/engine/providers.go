package engine

import (
	"context"
	"fmt"
	"os"
	"strings"

	"databasement/internal/model"
)

// provider implements the database-specific dump, restore, discovery and
// connection-test operations.
type provider interface {
	dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error
	restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, options model.RestoreOptions, targetDB, inputFile string, log Logger) error
	listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error)
	test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error)
	dumpExtension(sc ServerConfig) string
}

func providerFor(dbType string) (provider, error) {
	switch model.DatabaseType(dbType) {
	case model.DatabaseMySQL:
		return mysqlProvider{}, nil
	case model.DatabasePostgres:
		return postgresProvider{}, nil
	case model.DatabaseSQLite:
		return sqliteProvider{}, nil
	case model.DatabaseRedis:
		return redisProvider{}, nil
	case model.DatabaseMongoDB:
		return mongodbProvider{}, nil
	case model.DatabaseMSSQL:
		return mssqlProvider{}, nil
	case model.DatabaseFirebird:
		return firebirdProvider{}, nil
	default:
		return nil, fmt.Errorf("unsupported database type: %s", dbType)
	}
}

// findClient resolves a client binary from an environment override and PATH
// fallbacks.
func findClient(e *Engine, envKey string, fallbacks ...string) (string, error) {
	return e.findBinary(envBinary(envKey, fallbacks...)...)
}

// splitFlags splits a user-supplied flag string into argv entries, honoring
// single and double quotes so values may contain spaces.
func splitFlags(raw string) []string {
	var out []string
	var cur strings.Builder
	inSingle, inDouble, escaped := false, false, false
	hasToken := false
	for _, r := range raw {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			hasToken = true
			continue
		}
		switch {
		case r == '\\' && !inSingle:
			escaped = true
			hasToken = true
		case r == '\'' && !inDouble:
			inSingle = !inSingle
			hasToken = true
		case r == '"' && !inSingle:
			inDouble = !inDouble
			hasToken = true
		case (r == ' ' || r == '\t' || r == '\n' || r == '\r') && !inSingle && !inDouble:
			if hasToken {
				out = append(out, cur.String())
				cur.Reset()
				hasToken = false
			}
		default:
			cur.WriteRune(r)
			hasToken = true
		}
	}
	if hasToken {
		out = append(out, cur.String())
	}
	return out
}

func testSucceeded(details map[string]string) TestResult {
	if details == nil {
		details = map[string]string{}
	}
	return TestResult{Success: true, Message: "Connection successful", Details: details}
}

func testFailed(message string) TestResult {
	if message == "" {
		message = "Connection failed"
	}
	return TestResult{Success: false, Message: message}
}

// runWithInputFile runs a command feeding inputPath as stdin.
func (e *Engine) runWithInputFile(ctx context.Context, binary string, args, env []string, inputPath string) error {
	file, err := os.Open(inputPath)
	if err != nil {
		return fmt.Errorf("open input file: %w", err)
	}
	defer file.Close()
	return e.run(ctx, binary, args, env, file, nil)
}

// runArgs writes stdout of a command to outFile after removing any previous
// contents, verifying that a non-empty file was produced.
func (e *Engine) runArgsToFile(ctx context.Context, binary string, args, env []string, outFile string) error {
	_ = os.Remove(outFile)
	if err := e.runToFile(ctx, binary, args, env, outFile); err != nil {
		return err
	}
	info, err := os.Stat(outFile)
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		_ = os.Remove(outFile)
		return fmt.Errorf("%s produced an empty dump", binary)
	}
	return nil
}
