package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testLogEntry struct {
	level   string
	message string
}

func captureLogs() (*[]testLogEntry, Logger) {
	entries := &[]testLogEntry{}
	return entries, FuncLogger(func(level, message string) {
		*entries = append(*entries, testLogEntry{level: level, message: message})
	})
}

func requireShell(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not available on this host")
	}
}

func logHasEntry(entries []testLogEntry, level, message string) bool {
	for _, entry := range entries {
		if entry.level == level && entry.message == message {
			return true
		}
	}
	return false
}

func logHasMessageContaining(entries []testLogEntry, level, fragment string) bool {
	for _, entry := range entries {
		if entry.level == level && strings.Contains(entry.message, fragment) {
			return true
		}
	}
	return false
}

func TestRunPostScriptWritesEnvAndLogsOutput(t *testing.T) {
	requireShell(t)
	marker := filepath.Join(t.TempDir(), "hook.txt")
	script := `
printf '%s|%s\n' "$BACKUP_SERVER_NAME" "$BACKUP_DATABASE_NAME" > "$HOOK_OUT"
echo "hook output line"
echo "hook stderr line" >&2
`
	entries, log := captureLogs()
	e := New()
	e.runPostScript(context.Background(), "  "+script+"  ", "post-backup-script", t.TempDir(), []string{
		"HOOK_OUT=" + marker,
		"BACKUP_SERVER_NAME=Prod",
		"BACKUP_DATABASE_NAME=app",
	}, log)

	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatalf("read hook marker: %v", err)
	}
	if got := strings.TrimSpace(string(data)); got != "Prod|app" {
		t.Fatalf("hook environment = %q, want Prod|app", got)
	}
	for _, want := range []string{
		"Running post backup script",
		"hook output line",
		"hook stderr line",
	} {
		if !logHasMessageContaining(*entries, "info", want) {
			t.Fatalf("missing info log %q in %+v", want, *entries)
		}
	}
	if !logHasEntry(*entries, "success", "Post backup script completed successfully") {
		t.Fatalf("missing success log in %+v", *entries)
	}
	for _, entry := range *entries {
		if entry.level == "warning" {
			t.Fatalf("unexpected warning log: %+v", entry)
		}
	}
}

func TestRunPostScriptSkipsEmptyScript(t *testing.T) {
	entries, log := captureLogs()
	New().runPostScript(context.Background(), "   \n\t ", "post-backup-script", t.TempDir(), nil, log)
	if len(*entries) != 0 {
		t.Fatalf("empty script should log nothing, got %+v", *entries)
	}
}

func TestRunPostScriptFailureLogsWarning(t *testing.T) {
	requireShell(t)
	script := `
echo "hook before failure"
echo "hook failure detail" >&2
exit 7
`
	entries, log := captureLogs()
	New().runPostScript(context.Background(), script, "post-backup-script", t.TempDir(), nil, log)

	if !logHasMessageContaining(*entries, "info", "hook before failure") ||
		!logHasMessageContaining(*entries, "info", "hook failure detail") {
		t.Fatalf("script output was not logged: %+v", *entries)
	}
	if !logHasEntry(*entries, "warning", "Post backup script failed with a non-zero exit code") {
		t.Fatalf("missing failure warning: %+v", *entries)
	}
}

func TestRunPostScriptTimeoutKillsProcessGroup(t *testing.T) {
	requireShell(t)
	marker := filepath.Join(t.TempDir(), "late.txt")
	script := fmt.Sprintf(`
echo "hook started"
( sleep 0.5; echo late > %s ) &
sleep 0.5
`, quoteShell(marker))

	e := &Engine{PostScriptTimeout: 150 * time.Millisecond}
	entries, log := captureLogs()
	started := time.Now()
	e.runPostScript(context.Background(), script, "post-backup-script", t.TempDir(), nil, log)
	elapsed := time.Since(started)
	if elapsed > 2*time.Second {
		t.Fatalf("timeout did not kill the script promptly: %v", elapsed)
	}
	if !logHasMessageContaining(*entries, "info", "hook started") {
		t.Fatalf("output before timeout was not logged: %+v", *entries)
	}
	if !logHasMessageContaining(*entries, "warning", "timed out after 150ms and was killed") {
		t.Fatalf("missing timeout warning: %+v", *entries)
	}

	// The background child would write the marker after 500ms if the whole
	// process group had not been killed.
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatalf("background child survived the timeout and wrote %s", marker)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stat marker: %v", err)
	}
}

func quoteShell(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
