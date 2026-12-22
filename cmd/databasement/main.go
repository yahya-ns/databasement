// Command databasement is a single-binary, self-hosted database backup
// manager. Running it without arguments starts the web server, the embedded
// worker pool and the scheduler. Running `databasement agent` starts a remote
// agent that claims and executes jobs from a Databasement server.
package main

import (
	"context"
	"errors"
	"fmt"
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
	if err := run(); err != nil {
		log.Printf("databasement: %v", err)
		os.Exit(1)
	}
}

func run() error {
	logger := log.New(os.Stdout, "", log.LstdFlags|log.LUTC)

	mode := "serve"
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "serve":
			mode = "serve"
		case "agent":
			mode = "agent"
		case "verify-files":
			if len(os.Args) > 2 && (os.Args[2] == "--help" || os.Args[2] == "-h") {
				printVerifyFilesUsage()
				return nil
			}
			mode = "verify-files"
		case "cleanup-snapshots", "cleanup:snapshots":
			for _, arg := range os.Args[2:] {
				if arg == "--help" || arg == "-h" {
					printCleanupSnapshotsUsage()
					return nil
				}
			}
			mode = "cleanup-snapshots"
		case "help", "--help", "-h":
			printUsage()
			return nil
		case "version", "--version", "-v":
			fmt.Printf("databasement %s (%s)\n", config.Version, commit)
			return nil
		default:
			return fmt.Errorf("unknown command %q (usage: databasement [serve|agent|verify-files|cleanup-snapshots|version])", os.Args[1])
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
		return runVerifyFiles(ctx, cfg, logger)
	case "cleanup-snapshots":
		dryRun := false
		for _, arg := range os.Args[2:] {
			switch arg {
			case "--dry-run":
				dryRun = true
			default:
				return fmt.Errorf("unknown option %q for cleanup-snapshots", arg)
			}
		}
		return runCleanupSnapshots(ctx, cfg, dryRun, logger)
	default:
		return runServer(ctx, cfg, logger)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stdout, "Usage: databasement [command]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Commands:")
	fmt.Fprintln(os.Stdout, "  serve          Start the web server, embedded workers and scheduler (default)")
	fmt.Fprintln(os.Stdout, "  agent          Start the remote agent loop")
	fmt.Fprintln(os.Stdout, "  verify-files   Verify that snapshot files still exist on their volumes")
	fmt.Fprintln(os.Stdout, "  cleanup-snapshots [--dry-run]  Delete unlocked snapshots past their retention policy")
	fmt.Fprintln(os.Stdout, "  version        Print the version and build commit")
}

func printCleanupSnapshotsUsage() {
	fmt.Fprintln(os.Stdout, "Usage: databasement cleanup-snapshots [--dry-run]")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Deletes unlocked snapshots that exceeded their backup configuration's")
	fmt.Fprintln(os.Stdout, "retention policy (days or GFS). Use --dry-run to only count them.")
	fmt.Fprintln(os.Stdout, "Runs without starting the HTTP server, workers or scheduler.")
}

func printVerifyFilesUsage() {
	fmt.Fprintln(os.Stdout, "Usage: databasement verify-files")
	fmt.Fprintln(os.Stdout, "")
	fmt.Fprintln(os.Stdout, "Checks every stored snapshot copy on its volume, marks missing files and")
	fmt.Fprintln(os.Stdout, "records the verification time. Runs without starting the HTTP server or worker.")
}

// runVerifyFiles opens the store directly and verifies every organization's
// snapshot files without starting the server, workers or scheduler.
func runVerifyFiles(ctx context.Context, cfg *config.Config, logger *log.Logger) error {
	if err := cfg.EnsureDataDir(); err != nil {
		return err
	}
	cipher, err := cryptox.LoadOrCreateKey(cfg.AppKey, filepath.Join(cfg.DataDir, "app.key"))
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath, cipher)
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
		fmt.Fprintf(os.Stdout, "Organization %s: %d snapshot(s), %d file(s) checked, %d missing (%d newly missing)\n",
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
func runCleanupSnapshots(ctx context.Context, cfg *config.Config, dryRun bool, logger *log.Logger) error {
	if err := cfg.EnsureDataDir(); err != nil {
		return err
	}
	cipher, err := cryptox.LoadOrCreateKey(cfg.AppKey, filepath.Join(cfg.DataDir, "app.key"))
	if err != nil {
		return err
	}
	st, err := store.Open(cfg.DBPath, cipher)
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
		fmt.Fprintf(os.Stdout, "%d expired snapshot(s) would be deleted\n", deleted)
	} else {
		fmt.Fprintf(os.Stdout, "%d expired snapshot(s) deleted\n", deleted)
	}
	return nil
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
