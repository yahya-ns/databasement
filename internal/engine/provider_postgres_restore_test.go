package engine

import (
	"strings"
	"testing"

	"databasement/internal/model"
)

func TestPostgresOwnershipStatements(t *testing.T) {
	statements := PostgresOwnershipStatements("app db", `al"ice`, false)
	if len(statements) != 2 {
		t.Fatalf("expected 2 statements, got %v", statements)
	}
	if statements[0] != `ALTER DATABASE "app db" OWNER TO "al""ice"` {
		t.Errorf("unexpected owner statement: %q", statements[0])
	}
	if statements[1] != `SET ROLE "al""ice"` {
		t.Errorf("unexpected role statement: %q", statements[1])
	}
	preserved := PostgresOwnershipStatements("appdb", "alice", true)
	if len(preserved) != 1 {
		t.Fatalf("privilege-preserving snapshot should only alter database owner: %v", preserved)
	}
}

func TestPostgresRestoreArgsOptions(t *testing.T) {
	sc := ServerConfig{Host: "db", Port: 5432, Username: "admin"}
	custom := postgresRestoreArgs(sc, "custom", model.RestoreOptions{
		ParallelRestore: true,
		OwnerUser:       "alice",
	}, false, "appdb", "dump")
	joined := strings.Join(custom, " ")
	for _, want := range []string{"--jobs=4", `--role="alice"`, "--clean", "--if-exists", "--dbname=appdb", "dump"} {
		if !strings.Contains(joined, want) {
			t.Errorf("custom args missing %q: %v", want, custom)
		}
	}
	preserved := postgresRestoreArgs(sc, "custom", model.RestoreOptions{OwnerUser: "alice"}, true, "appdb", "dump")
	if strings.Contains(strings.Join(preserved, " "), "--role=") {
		t.Errorf("privilege-preserving restore must not pass --role: %v", preserved)
	}
	plain := postgresRestoreArgs(sc, "plain", model.RestoreOptions{OwnerUser: "alice"}, false, "appdb", "dump.sql")
	plainJoined := strings.Join(plain, " ")
	if !strings.Contains(plainJoined, `-c SET ROLE "alice"`) {
		t.Errorf("plain restore should set role before -f: %v", plain)
	}
	customNoParallel := postgresRestoreArgs(sc, "custom", model.RestoreOptions{}, false, "appdb", "dump")
	if strings.Contains(strings.Join(customNoParallel, " "), "--jobs=") {
		t.Errorf("parallel jobs should be opt-in: %v", customNoParallel)
	}
}

func TestMySQLPrepareSQLForce(t *testing.T) {
	plain := mysqlPrepareSQL("appdb", false)
	if strings.Contains(plain, "DROP DATABASE") || !strings.Contains(plain, "CREATE DATABASE IF NOT EXISTS `appdb`") {
		t.Errorf("unexpected non-force prepare SQL: %q", plain)
	}
	forced := mysqlPrepareSQL("appdb", true)
	if !strings.HasPrefix(forced, "DROP DATABASE IF EXISTS `appdb`; CREATE DATABASE IF NOT EXISTS `appdb`") {
		t.Errorf("unexpected force prepare SQL: %q", forced)
	}
}
