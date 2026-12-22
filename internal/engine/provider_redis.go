package engine

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"databasement/internal/model"
)

type redisProvider struct{}

func redisBaseArgs(sc ServerConfig) []string {
	args := []string{"-h", sc.Host, "-p", strconv.Itoa(sc.PortOr(6379))}
	if sc.ExtraBool("ssl_enabled") {
		args = append(args, "--tls", "--insecure")
	}
	if sc.Password != "" {
		if sc.Username != "" {
			args = append(args, "--user", sc.Username)
		}
		args = append(args, "--pass", sc.Password)
	}
	args = append(args, "--no-auth-warning")
	return args
}

func redisClient(e *Engine) (string, error) {
	return findClient(e, "DATABASEMENT_REDIS_CLI", "redis-cli")
}

func (redisProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	client, err := redisClient(e)
	if err != nil {
		return err
	}
	args := redisBaseArgs(sc)
	args = append(args, splitFlags(sc.ExtraString("dump_flags"))...)
	args = append(args, "--rdb", "-")
	return e.runArgsToFile(ctx, client, args, nil, outFile)
}

func (redisProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, _ model.RestoreOptions, targetDB, inputFile string, log Logger) error {
	return fmt.Errorf("restore is not supported for Redis")
}

func (redisProvider) listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error) {
	return []string{model.AllDatabasesName}, nil
}

func (redisProvider) test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	client, err := redisClient(e)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	args := append(redisBaseArgs(sc), "PING")
	out, err := e.output(ctx, client, args, nil, nil)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	if !strings.Contains(out, "PONG") {
		return testFailed("Unexpected response from Redis server: " + strings.TrimSpace(out)), nil
	}
	details := map[string]string{}
	if info, infoErr := e.output(ctx, client, append(redisBaseArgs(sc), "INFO", "server"), nil, nil); infoErr == nil {
		for _, line := range strings.Split(info, "\n") {
			line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
			for _, key := range []string{"redis_version", "used_memory_human", "os"} {
				if strings.HasPrefix(line, key+":") {
					details[key] = strings.TrimSpace(strings.TrimPrefix(line, key+":"))
				}
			}
		}
	}
	version := details["redis_version"]
	if version == "" {
		version = "unknown"
	}
	details["dbms"] = "Redis " + version
	details["output"] = "PONG"
	return testSucceeded(details), nil
}

func (redisProvider) dumpExtension(ServerConfig) string { return "rdb" }
