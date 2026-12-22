package engine

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestPostgresClientMajor(t *testing.T) {
	cases := map[int]int{
		13: 16,
		15: 16,
		16: 16,
		17: 17,
		18: 18,
	}
	for serverMajor, want := range cases {
		if got := postgresClientMajor(serverMajor); got != want {
			t.Errorf("postgresClientMajor(%d) = %d, want %d", serverMajor, got, want)
		}
	}
}

func TestParsePostgresServerMajor(t *testing.T) {
	cases := map[string]int{
		"160016\n":     16,
		" 170004\r\n":  17,
		"180002":       18,
		"90624":        9,
		"":             0,
		"not-a-number": 0,
	}
	for raw, want := range cases {
		if got := parsePostgresServerMajor(raw); got != want {
			t.Errorf("parsePostgresServerMajor(%q) = %d, want %d", raw, got, want)
		}
	}
}

func TestFindPostgresClientSelectsVersionedBuild(t *testing.T) {
	root := t.TempDir()
	oldDirs := postgresClientBinDirs
	postgresClientBinDirs = []string{filepath.Join(root, "postgresql%d")}
	t.Cleanup(func() { postgresClientBinDirs = oldDirs })

	t.Setenv("DATABASEMENT_PG_DUMP", "")

	for _, major := range []int{16, 17, 18} {
		dir := filepath.Join(root, "postgresql"+strconv.Itoa(major))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "pg_dump"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	e := New()
	cases := map[int]string{
		15: filepath.Join(root, "postgresql16", "pg_dump"),
		16: filepath.Join(root, "postgresql16", "pg_dump"),
		17: filepath.Join(root, "postgresql17", "pg_dump"),
		18: filepath.Join(root, "postgresql18", "pg_dump"),
	}
	for serverMajor, want := range cases {
		got, err := findPostgresClient(e, "DATABASEMENT_PG_DUMP", "pg_dump", serverMajor)
		if err != nil {
			t.Fatalf("findPostgresClient(%d): %v", serverMajor, err)
		}
		if got != want {
			t.Errorf("findPostgresClient(%d) = %q, want %q", serverMajor, got, want)
		}
	}
}

func TestFindPostgresClientPrefersEnvOverride(t *testing.T) {
	root := t.TempDir()
	oldDirs := postgresClientBinDirs
	postgresClientBinDirs = []string{filepath.Join(root, "postgresql%d")}
	t.Cleanup(func() { postgresClientBinDirs = oldDirs })

	versionedDir := filepath.Join(root, "postgresql16")
	if err := os.MkdirAll(versionedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(versionedDir, "pg_dump"), []byte("versioned"), 0o755); err != nil {
		t.Fatal(err)
	}
	override := filepath.Join(root, "custom-pg-dump")
	if err := os.WriteFile(override, []byte("override"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DATABASEMENT_PG_DUMP", override)

	got, err := findPostgresClient(New(), "DATABASEMENT_PG_DUMP", "pg_dump", 16)
	if err != nil {
		t.Fatal(err)
	}
	if got != override {
		t.Errorf("findPostgresClient() = %q, want override %q", got, override)
	}
}

func TestLogPostgresLegacyClientWarnsOnlyOnPathFallback(t *testing.T) {
	var lines []string
	log := FuncLogger(func(level, message string) { lines = append(lines, level+": "+message) })

	logPostgresLegacyClient(log, "/usr/lib/postgresql/16/bin/pg_dump", 16)
	logPostgresLegacyClient(log, "pg_dump", 17)
	if len(lines) != 0 {
		t.Fatalf("expected no warnings, got %v", lines)
	}

	logPostgresLegacyClient(log, "pg_dump", 15)
	if len(lines) != 1 {
		t.Fatalf("expected one warning, got %v", lines)
	}
	if lines[0][:9] != "warning: " {
		t.Errorf("unexpected log line %q", lines[0])
	}
}
