package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"strings"

	"databasement/internal/config"
	"databasement/internal/engine"
	"databasement/internal/jobs"
	"databasement/internal/model"
	"databasement/internal/store"
)

func printBackupUsage(w io.Writer) {
	fmt.Fprintln(w, "Usage: databasement backup --backup <id> | --server <id> | --org <id>")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Runs a backup configuration immediately, synchronously, without starting")
	fmt.Fprintln(w, "the HTTP server, worker pool or scheduler.")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Options:")
	fmt.Fprintln(w, "  --backup <id>  Run the backup configuration with this ID")
	fmt.Fprintln(w, "  --server <id>  Run the primary backup configuration of this database server")
	fmt.Fprintln(w, "  --org <id>     Run every enabled backup configuration in this organization")
	fmt.Fprintln(w, "  --help         Show this help")
	fmt.Fprintln(w, "")
	fmt.Fprintln(w, "Jobs assigned to a remote agent are queued for the agent and reported as pending.")
}

type backupCommandOptions struct {
	backupID string
	serverID string
	orgID    string
}

func parseBackupOptions(args []string) (backupCommandOptions, error) {
	var opts backupCommandOptions
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" || arg == "-h" {
			return opts, errHelp
		}
		name, value, hasValue := strings.Cut(arg, "=")
		if !strings.HasPrefix(name, "--") {
			return opts, fmt.Errorf("unexpected argument %q for backup", arg)
		}
		if !hasValue {
			if i+1 >= len(args) {
				return opts, fmt.Errorf("option %s requires a value", name)
			}
			i++
			value = args[i]
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return opts, fmt.Errorf("option %s requires a non-empty value", name)
		}
		switch name {
		case "--backup", "--backup-id":
			opts.backupID = value
		case "--server", "--server-id":
			opts.serverID = value
		case "--org", "--organization", "--organization-id":
			opts.orgID = value
		default:
			return opts, fmt.Errorf("unknown option %q for backup", name)
		}
	}
	targets := 0
	for _, v := range []string{opts.backupID, opts.serverID, opts.orgID} {
		if v != "" {
			targets++
		}
	}
	if targets == 0 {
		return opts, errors.New("backup requires one of --backup, --server or --org")
	}
	if targets > 1 {
		return opts, errors.New("backup accepts only one of --backup, --server or --org")
	}
	return opts, nil
}

// errHelp signals that the caller asked for usage text instead of execution.
var errHelp = errors.New("help requested")

// runBackupCommand opens the store directly and runs the requested backup
// configuration(s) without starting the HTTP server, workers or scheduler.
func runBackupCommand(ctx context.Context, cfg *config.Config, opts backupCommandOptions, stdout, stderr io.Writer, logger *log.Logger) error {
	st, _, key, err := openCLIStore(cfg)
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
	svc := jobs.New(st, eng, logger, 1)
	svc.MailConfig = cfg.Mail

	backups, err := resolveBackupTargets(st, opts)
	if err != nil {
		return err
	}
	if len(backups) == 0 {
		fmt.Fprintln(stdout, "No backup configurations matched.")
		return nil
	}

	failed := false
	for _, target := range backups {
		label := target.backup.ID
		if target.serverName != "" {
			label = fmt.Sprintf("%s (%s)", target.serverName, target.backup.ID)
		}
		fmt.Fprintf(stdout, "Running backup %s...\n", label)
		ran, err := svc.RunBackupConfigSync(ctx, target.backup)
		if err != nil {
			fmt.Fprintf(stderr, "Backup %s failed: %v\n", label, err)
			failed = true
			continue
		}
		for _, job := range ran {
			if job.Status == model.JobPending && job.AgentID != nil {
				fmt.Fprintf(stdout, "  queued for agent: job %s database %s\n", job.ID, job.DatabaseName)
				continue
			}
			detail := ""
			if job.SnapshotID != "" {
				detail = fmt.Sprintf(" (snapshot %s)", job.SnapshotID)
			}
			fmt.Fprintf(stdout, "  job %s database %s: %s%s\n", job.ID, job.DatabaseName, job.Status, detail)
			if job.Status == model.JobFailed || job.Status == model.JobCancelled {
				failed = true
				if job.ErrorMessage != "" {
					fmt.Fprintf(stderr, "    %s\n", job.ErrorMessage)
				}
			}
		}
	}
	if failed {
		return errors.New("one or more backups failed")
	}
	return nil
}

type backupTarget struct {
	backup     *model.Backup
	serverName string
}

func resolveBackupTargets(st *store.Store, opts backupCommandOptions) ([]backupTarget, error) {
	switch {
	case opts.backupID != "":
		backup, err := st.FindBackup(opts.backupID)
		if err != nil {
			if store.IsNotFound(err) {
				return nil, fmt.Errorf("backup configuration not found: %s", opts.backupID)
			}
			return nil, err
		}
		srv, err := st.FindServer(backup.DatabaseServerID)
		if err != nil {
			return nil, fmt.Errorf("load server for backup %s: %w", backup.ID, err)
		}
		return []backupTarget{{backup: backup, serverName: srv.Name}}, nil
	case opts.serverID != "":
		srv, err := st.FindServer(opts.serverID)
		if err != nil {
			if store.IsNotFound(err) {
				return nil, fmt.Errorf("database server not found: %s", opts.serverID)
			}
			return nil, err
		}
		backup, err := st.PrimaryBackup(srv.ID)
		if err != nil {
			if store.IsNotFound(err) {
				return nil, fmt.Errorf("database server %s has no backup configuration", srv.ID)
			}
			return nil, err
		}
		return []backupTarget{{backup: backup, serverName: srv.Name}}, nil
	case opts.orgID != "":
		if _, err := st.GetOrganization(opts.orgID); err != nil {
			if store.IsNotFound(err) {
				return nil, fmt.Errorf("organization not found: %s", opts.orgID)
			}
			return nil, err
		}
		backups, err := st.ListBackupsForOrganization(opts.orgID)
		if err != nil {
			return nil, err
		}
		var targets []backupTarget
		for i := range backups {
			if backups[i].OrganizationID != opts.orgID {
				continue
			}
			srv, err := st.FindServer(backups[i].DatabaseServerID)
			if err != nil {
				return nil, fmt.Errorf("load server for backup %s: %w", backups[i].ID, err)
			}
			if !srv.BackupsEnabled {
				continue
			}
			targets = append(targets, backupTarget{backup: &backups[i], serverName: srv.Name})
		}
		return targets, nil
	default:
		return nil, errors.New("backup requires one of --backup, --server or --org")
	}
}
