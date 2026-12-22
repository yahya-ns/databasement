package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"databasement/internal/model"
)

type mongodbProvider struct{}

var mongodbExcludedDatabases = map[string]bool{
	"admin":  true,
	"local":  true,
	"config": true,
}

func mongoRawURLEncode(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}

func mongoValidHost(host string) bool {
	if host == "" {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == ':' || r == '[' || r == ']':
		default:
			return false
		}
	}
	return true
}

// mongoURI builds a MongoDB connection URI. A non-empty database is written in
// the path so mongodump scopes itself to that database (--uri is mutually
// exclusive with --db).
func mongoURI(sc ServerConfig, database string) (string, error) {
	host := strings.TrimSpace(sc.Host)
	if !mongoValidHost(host) {
		return "", fmt.Errorf("MongoDB host contains characters that are not valid in a connection URI")
	}
	srv := sc.ExtraBool("srv_enabled")
	scheme := "mongodb"
	hostPart := host
	if srv {
		scheme = "mongodb+srv"
	} else {
		hostPart = host + ":" + strconv.Itoa(sc.PortOr(27017))
	}
	hasCredentials := sc.Username != "" && sc.Password != ""
	credentials := ""
	if hasCredentials {
		credentials = mongoRawURLEncode(sc.Username) + ":" + mongoRawURLEncode(sc.Password) + "@"
	}
	params := []string{}
	if hasCredentials {
		authSource := strings.TrimSpace(sc.ExtraString("auth_source"))
		if authSource == "" {
			authSource = "admin"
		}
		params = append(params, "authSource="+mongoRawURLEncode(authSource))
	}
	if opts := strings.TrimLeft(strings.TrimSpace(sc.ExtraString("connection_options")), "?&"); opts != "" {
		params = append(params, opts)
	}
	path := ""
	if database != "" {
		path = "/" + mongoRawURLEncode(database)
	}
	uri := scheme + "://" + credentials + hostPart + path
	if len(params) > 0 {
		if path == "" {
			uri += "/"
		}
		uri += "?" + strings.Join(params, "&")
	}
	return uri, nil
}

func mongoShell(e *Engine) (string, error) {
	return findClient(e, "DATABASEMENT_MONGOSH", "mongosh", "mongo")
}

func (mongodbProvider) dump(ctx context.Context, e *Engine, sc ServerConfig, cfg BackupConfig, dbName, outFile string, log Logger) error {
	mongodump, err := findClient(e, "DATABASEMENT_MONGODUMP", "mongodump")
	if err != nil {
		return err
	}
	uri, err := mongoURI(sc, dbName)
	if err != nil {
		return err
	}
	args := []string{"--uri=" + uri}
	args = append(args, splitFlags(sc.ExtraString("dump_flags"))...)
	args = append(args, "--archive")
	return e.runArgsToFile(ctx, mongodump, args, nil, outFile)
}

func (mongodbProvider) restore(ctx context.Context, e *Engine, sc ServerConfig, snap *SnapshotRef, _ model.RestoreOptions, targetDB, inputFile string, log Logger) error {
	mongorestore, err := findClient(e, "DATABASEMENT_MONGORESTORE", "mongorestore")
	if err != nil {
		return err
	}
	if snap == nil || snap.DatabaseName == "" {
		return fmt.Errorf("source database name is missing from snapshot")
	}
	if targetDB == "" {
		return fmt.Errorf("target database name is required")
	}
	uri, err := mongoURI(sc, "")
	if err != nil {
		return err
	}
	args := []string{
		"--uri=" + uri,
		"--archive=" + inputFile,
		"--nsFrom=" + snap.DatabaseName + ".*",
		"--nsTo=" + targetDB + ".*",
		"--drop",
	}
	return e.run(ctx, mongorestore, args, nil, nil, nil)
}

func (mongodbProvider) listDatabases(ctx context.Context, e *Engine, sc ServerConfig, log Logger) ([]string, error) {
	mongosh, err := mongoShell(e)
	if err != nil {
		return nil, err
	}
	uri, err := mongoURI(sc, "")
	if err != nil {
		return nil, err
	}
	script := `JSON.stringify(db.adminCommand({listDatabases:1, nameOnly:true}).databases.map(function(d){return d.name}))`
	out, err := e.output(ctx, mongosh, []string{"--quiet", uri, "--eval", script}, nil, nil)
	if err != nil {
		return nil, err
	}
	payload := extractJSON(out)
	var names []string
	if err := json.Unmarshal([]byte(payload), &names); err != nil {
		return nil, fmt.Errorf("unexpected output from MongoDB shell: %s", strings.TrimSpace(out))
	}
	databases := []string{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || mongodbExcludedDatabases[name] {
			continue
		}
		databases = append(databases, name)
	}
	return databases, nil
}

func (mongodbProvider) test(ctx context.Context, e *Engine, sc ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	mongosh, err := mongoShell(e)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	uri, err := mongoURI(sc, "")
	if err != nil {
		return testFailed(err.Error()), nil
	}
	script := `JSON.stringify({ok:1, version: db.version()})`
	out, err := e.output(ctx, mongosh, []string{"--quiet", uri, "--eval", script}, nil, nil)
	if err != nil {
		return testFailed(err.Error()), nil
	}
	version := ""
	payload := extractJSON(out)
	var parsed struct {
		OK      int    `json:"ok"`
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(payload), &parsed) == nil {
		version = parsed.Version
	}
	if version == "" {
		version = "MongoDB"
	} else {
		version = "MongoDB " + version
	}
	return testSucceeded(map[string]string{"dbms": version, "output": strings.TrimSpace(out)}), nil
}

func (mongodbProvider) dumpExtension(ServerConfig) string { return "archive" }

// extractJSON returns the JSON object/array embedded in shell output.
func extractJSON(output string) string {
	trimmed := strings.TrimSpace(output)
	start := -1
	end := -1
	for i, r := range trimmed {
		if r == '{' || r == '[' {
			if start == -1 {
				start = i
			}
		}
		if r == '}' || r == ']' {
			end = i
		}
	}
	if start >= 0 && end > start {
		return trimmed[start : end+1]
	}
	return trimmed
}
