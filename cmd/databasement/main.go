// Command databasement is a single-binary, self-hosted database backup
// manager. Running it without arguments starts the web server, the embedded
// worker pool and the scheduler. Running `databasement agent` starts a remote
// agent that claims and executes jobs from a Databasement server.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"databasement/internal/agent"
	"databasement/internal/api"
	"databasement/internal/config"
	"databasement/internal/cryptox"
	"databasement/internal/engine"
	"databasement/internal/jobs"
	"databasement/internal/store"
	"databasement/web"
)

// commit is overridden at build time with -ldflags "-X main.commit=...".
var commit = "dev"

func main() {
	if err := runCLI(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		log.Printf("databasement: %v", err)
		os.Exit(1)
	}
}

// runCLI parses the command line, loads the configuration and dispatches the
// requested command. It is kept separate from main so commands can be tested
// without exiting the test process.
func runCLI(args []string, stdout, stderr io.Writer) error {
	logger := log.New(stdout, "", log.LstdFlags|log.LUTC)

	mode := "serve"
	dryRun := false
	var backupOpts backupCommandOptions
	var reencryptOpts reencryptCommandOptions
	if len(args) > 0 {
		switch args[0] {
		case "serve":
			mode = "serve"
		case "agent":
			mode = "agent"
		case "verify-files":
			for _, arg := range args[1:] {
				if arg == "--help" || arg == "-h" {
					printVerifyFilesUsage(stdout)
					return nil
				}
				return fmt.Errorf("unknown option %q for verify-files", arg)
			}
			mode = "verify-files"
		case "cleanup-snapshots", "cleanup:snapshots":
			for _, arg := range args[1:] {
				switch arg {
				case "--help", "-h":
					printCleanupSnapshotsUsage(stdout)
					return nil
				case "--dry-run":
					dryRun = true
				default:
					return fmt.Errorf("unknown option %q for cleanup-snapshots", arg)
				}
			}
			mode = "cleanup-snapshots"
		case "backup", "backup:run", "backups:run":
			parsed, err := parseBackupOptions(args[1:])
			if errors.Is(err, errHelp) {
				printBackupUsage(stdout)
				return nil
			}
			if err != nil {
				return err
			}
			backupOpts = parsed
			mode = "backup"
		case "reencrypt-secrets", "key:reencrypt":
			parsed, err := parseReencryptOptions(args[1:])
			if errors.Is(err, errHelp) {
				printReencryptSecretsUsage(stdout)
				return nil
			}
			if err != nil {
				return err
			}
			reencryptOpts = parsed
			mode = "reencrypt-secrets"
		case "help", "--help", "-h":
			printUsage(stdout)
			return nil
		case "version", "--version", "-v":
			fmt.Fprintf(stdout, "databasement %s (%s)\n", config.Version, commit)
			return nil
		default:
			return fmt.Errorf("unknown command %q (usage: databasement [serve|agent|verify-files|cleanup-snapshots|backup|reencrypt-secrets|version])", args[0])
		}
	}

	cfg, err := config.Load()
	if err != nil {
		return err
	}
	if mode == "serve" && cfg.AgentMode {
		mode = "agent"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch mode {
	case "agent":
		return runAgent(ctx, cfg, logger)
	case "verify-files":
		return runVerifyFiles(ctx, cfg, stdout, logger)
	case "cleanup-snapshots":
		return runCleanupSnapshots(ctx, cfg, dryRun, stdout, logger)
	case "backup":
		return runBackupCommand(ctx, cfg, backupOpts, stdout, stderr, logger)
	case "reencrypt-secrets":
		return runReencryptSecrets(cfg, reencryptOpts, stdout)
	default:
		return runServer(ctx, cfg, logger)
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: databasement [command]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Commands:")
	fmt.Fprintln(w, "  serve          Start the web server, embedded workers and scheduler (default)")
	fmt.Fprintln(w, "  agent          Start the remote agent loop")
	fmt.Fprintln(w, "  verify-files   Verify that snapshot files still exist on their volumes")
	fmt.Fprintln(w, "  cleanup-snapshots [--dry-run]  Delete unlocked snapshots past their retention policy")
	fmt.Fprintln(w, "  backup --backup <id> | --server <id> | --org <id>  Run a backup immediately")
	fmt.Fprintln(w, "  reencrypt-secrets [--check] [--previous-key <key>]  Re-encrypt stored secrets after a key rotation")
	fmt.Fprintln(w, "  version        Print the version and build commit")
}

func printCleanupSnapshotsUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: databasement cleanup-snapshots [--dry-run]")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Deletes unlocked snapshots that exceeded their backup configuration's")
	fmt.Fprintln(w, "retention policy (days or GFS). Use --dry-run to only count them.")
	fmt.Fprintln(w, "Runs without starting the HTTP server, workers or scheduler.")
}

func printVerifyFilesUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: databasement verify-files")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Checks every stored snapshot copy on its volume, marks missing files and")
	fmt.Fprintln(w, "records the verification time. Runs without starting the HTTP server or worker.")
}

// runVerifyFiles opens the store directly and verifies every organization's
// snapshot files without starting the server, workers or scheduler.
func runVerifyFiles(ctx context.Context, cfg *config.Config, stdout io.Writer, logger *log.Logger) error {
	st, _, _, err := openCLIStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	svc := jobs.New(st, engine.New(), logger, 1)
	orgs, err := st.ListOrganizations()
	if err != nil {
		return err
	}
	failed := false
	for _, org := range orgs {
		result, verifyErr := svc.VerifySnapshotFiles(ctx, org.ID)
		if verifyErr != nil {
			logger.Printf("verify-files: organization %s (%s): %v", org.Name, org.ID, verifyErr)
			failed = true
			continue
		}
		fmt.Fprintf(stdout, "Organization %s: %d snapshot(s), %d file(s) checked, %d missing (%d newly missing)\n",
			org.Name, result.Snapshots, result.Files, result.MissingFiles, result.NewlyMissing)
	}
	if failed {
		return fmt.Errorf("snapshot file verification failed for one or more organizations")
	}
	return nil
}

// runCleanupSnapshots applies every backup's retention policy directly without
// starting the server, workers or scheduler, and reports how many expired
// snapshots were removed (or would be removed in a dry run).
func runCleanupSnapshots(ctx context.Context, cfg *config.Config, dryRun bool, stdout io.Writer, logger *log.Logger) error {
	st, _, _, err := openCLIStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	svc := jobs.New(st, engine.New(), logger, 1)
	deleted, err := svc.ApplyRetentionAll(ctx, dryRun)
	if err != nil {
		return err
	}
	if dryRun {
		fmt.Fprintf(stdout, "%d expired snapshot(s) would be deleted\n", deleted)
	} else {
		fmt.Fprintf(stdout, "%d expired snapshot(s) deleted\n", deleted)
	}
	return nil
}

// openCLIStore opens the store for a CLI maintenance command that runs without
// an HTTP server, worker pool or scheduler.
func openCLIStore(cfg *config.Config) (*store.Store, *cryptox.Cipher, []byte, error) {
	if err := cfg.EnsureDataDir(); err != nil {
		return nil, nil, nil, err
	}
	key, err := cryptox.LoadOrCreateKeyMaterial(cfg.AppKey, filepath.Join(cfg.DataDir, "app.key"))
	if err != nil {
		return nil, nil, nil, err
	}
	cipher, err := cryptox.NewCipher(key)
	if err != nil {
		return nil, nil, nil, err
	}
	st, err := store.Open(cfg.DBPath, cipher)
	if err != nil {
		return nil, nil, nil, err
	}
	return st, cipher, key, nil
}

func runAgent(ctx context.Context, cfg *config.Config, logger *log.Logger) error {
	client := agent.NewClient(cfg.AgentURL, cfg.AgentToken, config.Version, commit, logger)
	logger.Printf("agent mode: connecting to %s (%s)", cfg.AgentURL, config.Version)
	if err := client.Run(ctx); err != nil {
		return err
	}
	logger.Printf("agent stopped")
	return nil
}

func runServer(ctx context.Context, cfg *config.Config, logger *log.Logger) error {
	if err := cfg.EnsureDataDir(); err != nil {
		return err
	}
	key, err := cryptox.LoadOrCreateKeyMaterial(cfg.AppKey, filepath.Join(cfg.DataDir, "app.key"))
	if err != nil {
		return err
	}
	cipher, err := cryptox.NewCipher(key)
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath, cipher)
	if err != nil {
		return err
	}
	defer st.Close()

	eng := engine.New()
	eng.WorkRoot = filepath.Join(cfg.DataDir, "tmp")
	eng.BackupEncryptionKey, err = config.ResolveBackupEncryptionKey(cfg.BackupEncryptionKey, key)
	if err != nil {
		return err
	}

	jobSvc := jobs.New(st, eng, logger, cfg.Workers)
	jobSvc.MailConfig = cfg.Mail
	jobSvc.Start(ctx)

	webFS := fs.FS(web.FS())
	server := api.NewServer(api.Deps{
		Store:   st,
		Jobs:    jobSvc,
		Engine:  eng,
		Cipher:  cipher,
		Web:     webFS,
		Version: config.Version,
		Commit:  commit,
		DataDir: cfg.DataDir,
		Debug:   cfg.Debug,
		Addr:    cfg.Addr,
		DBPath:  cfg.DBPath,
		AppURL:  cfg.AppURL,
		Mail:    cfg.Mail,
		Workers: cfg.Workers,
		Logger:  logger,
	})

	httpServer := &http.Server{
		Addr:              cfg.Addr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Printf("databasement %s listening on %s (data dir: %s, workers: %d)", config.Version, cfg.Addr, cfg.DataDir, cfg.Workers)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		logger.Printf("shutting down")
	case err := <-errCh:
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			jobSvc.Stop()
			return err
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	jobSvc.Stop()
	return nil
}
