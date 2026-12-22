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
		case "version", "--version", "-v":
			fmt.Printf("databasement %s (%s)\n", config.Version, commit)
			return nil
		default:
			return fmt.Errorf("unknown command %q (usage: databasement [serve|agent|version])", os.Args[1])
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

	if mode == "agent" {
		return runAgent(ctx, cfg, logger)
	}
	return runServer(ctx, cfg, logger)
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
	cipher, err := cryptox.LoadOrCreateKey(cfg.AppKey, filepath.Join(cfg.DataDir, "app.key"))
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

	jobSvc := jobs.New(st, eng, logger, cfg.Workers)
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
