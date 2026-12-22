package engine

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"databasement/internal/model"
)

// Engine runs backup, restore, discovery and connection-test operations.
type Engine struct {
	// WorkRoot is the parent directory for temporary job working directories.
	// Defaults to os.TempDir().
	WorkRoot string

	// PostScriptTimeout bounds a post-backup or post-restore hook script.
	// Defaults to DefaultPostScriptTimeout.
	PostScriptTimeout time.Duration

	// BackupEncryptionKey is the 7-Zip password injected into work orders for
	// encrypted backups and restores. It is never logged or returned by the API.
	BackupEncryptionKey string
}

// New returns an Engine using the system temp directory.
func New() *Engine {
	return &Engine{}
}

func (e *Engine) mkdirTemp() (string, error) {
	root := e.WorkRoot
	if root == "" {
		root = os.TempDir()
	}
	if err := os.MkdirAll(root, 0o750); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, "databasement-job-*")
}

func (e *Engine) findBinary(candidates ...string) (string, error) {
	for _, candidate := range candidates {
		if candidate == "" {
			continue
		}
		if strings.ContainsAny(candidate, `/\`) {
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
			continue
		}
		if resolved, err := exec.LookPath(candidate); err == nil {
			return resolved, nil
		}
	}
	return "", fmt.Errorf("required client binary not found: %s", strings.Join(candidates, " or "))
}

// envBinary returns the override from envKey first, then the fallbacks.
func envBinary(envKey string, fallbacks ...string) []string {
	out := make([]string, 0, len(fallbacks)+1)
	if override := strings.TrimSpace(os.Getenv(envKey)); override != "" {
		out = append(out, override)
	}
	return append(out, fallbacks...)
}

// run executes a command with stdout/stderr wiring. The error includes the
// tail of stderr so the job log explains what the client complained about.
func (e *Engine) run(ctx context.Context, binary string, args, env []string, stdin io.Reader, stdout io.Writer) error {
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = stdin
	if stdout != nil {
		cmd.Stdout = stdout
	} else {
		cmd.Stdout = io.Discard
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s interrupted: %v", filepath.Base(binary), ctx.Err())
		}
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 1500 {
			msg = msg[len(msg)-1500:]
		}
		if msg != "" {
			return fmt.Errorf("%s: %s", filepath.Base(binary), msg)
		}
		return fmt.Errorf("%s: %w", filepath.Base(binary), err)
	}
	return nil
}

func (e *Engine) output(ctx context.Context, binary string, args, env []string, stdin io.Reader) (string, error) {
	var out bytes.Buffer
	if err := e.run(ctx, binary, args, env, stdin, &out); err != nil {
		return out.String(), err
	}
	return out.String(), nil
}

// runToFile runs a command whose stdout is the dump stream and writes it to
// target.
func (e *Engine) runToFile(ctx context.Context, binary string, args, env []string, target string) error {
	file, err := os.Create(target)
	if err != nil {
		return fmt.Errorf("create dump file: %w", err)
	}
	defer file.Close()
	if err := e.run(ctx, binary, args, env, nil, file); err != nil {
		_ = os.Remove(target)
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	info, err := os.Stat(target)
	if err != nil {
		return err
	}
	if info.Size() == 0 {
		_ = os.Remove(target)
		return fmt.Errorf("%s produced an empty dump", filepath.Base(binary))
	}
	return nil
}

// effectiveServer returns the server config after opening an SSH tunnel when
// one is configured. TCP-based engines only; sockets and SQLite are unchanged.
func (e *Engine) effectiveServer(ctx context.Context, sc ServerConfig, log Logger) (ServerConfig, func(), error) {
	log = loggerOrNop(log)
	if sc.SSH == nil || sc.SSH.Host == "" {
		return sc, func() {}, nil
	}
	if sc.Host == "" || strings.HasPrefix(sc.Host, "/") || isSQLite(sc.Type) {
		return sc, func() {}, nil
	}
	tunnel, err := openTunnel(ctx, *sc.SSH, sc.Host, sc.Port, log)
	if err != nil {
		return sc, func() {}, fmt.Errorf("SSH tunnel failed: %w", err)
	}
	out := sc
	out.Host = "127.0.0.1"
	out.Port = tunnel.Port
	return out, tunnel.Close, nil
}

// Backup dumps one database, compresses it, and uploads the archive to every
// configured volume.
func (e *Engine) Backup(ctx context.Context, wo *WorkOrder, log Logger) (*BackupResult, error) {
	log = loggerOrNop(log)
	started := time.Now()
	prov, err := providerFor(wo.Server.Type)
	if err != nil {
		return nil, err
	}
	if len(wo.Volumes) == 0 {
		return nil, fmt.Errorf("no storage volume is attached to this backup configuration")
	}
	workDir, err := e.mkdirTemp()
	if err != nil {
		return nil, fmt.Errorf("create working directory: %w", err)
	}
	defer os.RemoveAll(workDir)

	sc, closeTunnel, err := e.effectiveServer(ctx, wo.Server, log)
	if err != nil {
		return nil, err
	}
	defer closeTunnel()
	if sc.Port != wo.Server.Port || sc.Host != wo.Server.Host {
		logf(log, "info", "SSH tunnel established: %s:%d -> %s:%d", sc.Host, sc.Port, wo.Server.Host, wo.Server.Port)
	}

	dbName := wo.DatabaseName
	if dbName == "" {
		dbName = model.AllDatabasesName
	}
	comp := compressionOrDefault(wo.Backup.CompressionType)
	level := normalizeLevel(comp, wo.Backup.CompressionLevel)
	encryptionKey := wo.Backup.EncryptionKey
	if encryptionKey == "" {
		encryptionKey = e.BackupEncryptionKey
	}

	rawExt := prov.dumpExtension(sc)
	dumpFormat := ""
	if sc.Type == string(model.DatabasePostgres) && sc.ExtraString("dump_format") == "custom" {
		dumpFormat = "custom"
	}
	rawPath := filepath.Join(workDir, "dump."+rawExt)
	logf(log, "info", "Dumping %s database: %s", sc.Type, dbName)
	if err := prov.dump(ctx, e, sc, wo.Backup, dbName, rawPath, log); err != nil {
		return nil, fmt.Errorf("dump failed: %w", err)
	}

	archivePath := filepath.Join(workDir, "archive."+comp.Extension())
	logf(log, "info", "Compressing dump with %s (level %d)", comp, level)
	if err := e.compressFile(ctx, rawPath, archivePath, comp, level, encryptionKey); err != nil {
		return nil, fmt.Errorf("compress failed: %w", err)
	}
	_ = os.Remove(rawPath)

	size, err := fileSize(archivePath)
	if err != nil {
		return nil, err
	}
	checksum, err := sha256File(archivePath)
	if err != nil {
		return nil, err
	}
	filename := buildFilename(sc.Name, dbName, rawExt, comp.Extension(), wo.Backup.Path, started)
	logf(log, "info", "Archive ready: %s (%s)", filename, humanSize(size))

	result := &BackupResult{
		Filename:        filename,
		FileSize:        size,
		Checksum:        checksum,
		DatabaseName:    dbName,
		DatabaseType:    sc.Type,
		CompressionType: string(comp),
		DumpFormat:      dumpFormat,
		StartedAt:       started.UTC().Format(model.TimeFormat),
		Metadata: map[string]any{
			"database_server": map[string]any{
				"host":          wo.Server.Host,
				"port":          wo.Server.Port,
				"username":      wo.Server.Username,
				"database_name": dbName,
			},
		},
		Files: []VolumeTransfer{},
	}
	if sc.ExtraBool("dump_privileges") {
		result.Metadata["dump_privileges"] = true
	}

	var failures []string
	var quotaErr error
	for _, vol := range wo.Volumes {
		transfer := VolumeTransfer{VolumeID: vol.ID, VolumeName: vol.Name, Status: "completed"}
		if err := checkStorageQuota(vol, size, log); err != nil {
			transfer.Status = "failed"
			transfer.Error = err.Error()
			failures = append(failures, fmt.Sprintf("%s (%v)", vol.Name, err))
			if quotaErr == nil && errors.Is(err, ErrStorageQuotaExceeded) {
				quotaErr = err
			}
			logf(log, "error", "Transfer to volume %s failed: %v", vol.Name, err)
			result.Files = append(result.Files, transfer)
			continue
		}
		logf(log, "info", "Transferring backup (%s) to volume: %s", humanSize(size), vol.Name)
		if err := PutFile(ctx, vol, archivePath, filename); err != nil {
			transfer.Status = "failed"
			transfer.Error = err.Error()
			failures = append(failures, fmt.Sprintf("%s (%v)", vol.Name, err))
			logf(log, "error", "Transfer to volume %s failed: %v", vol.Name, err)
		} else {
			logf(log, "success", "Transferred backup to volume %s", vol.Name)
		}
		result.Files = append(result.Files, transfer)
	}
	result.DurationMs = time.Since(started).Milliseconds()
	if len(failures) > 0 {
		uploadErr := fmt.Errorf("upload failed for volume(s): %s", strings.Join(failures, ", "))
		if quotaErr != nil {
			uploadErr = fmt.Errorf("%w: %s", ErrStorageQuotaExceeded, uploadErr)
		}
		return result, uploadErr
	}
	logf(log, "success", "Backup completed successfully (%s, checksum %s...)", humanSize(size), checksum[:16])
	volumeNames := make([]string, 0, len(wo.Volumes))
	for _, vol := range wo.Volumes {
		volumeNames = append(volumeNames, vol.Name)
	}
	e.runPostScript(ctx, wo.PostBackupScript, "post-backup-script", workDir, []string{
		"BACKUP_SERVER_ID=" + wo.Server.ID,
		"BACKUP_SERVER_NAME=" + wo.Server.Name,
		"BACKUP_DATABASE_NAME=" + result.DatabaseName,
		"BACKUP_DATABASE_TYPE=" + result.DatabaseType,
		"BACKUP_FILENAME=" + result.Filename,
		"BACKUP_FILE_SIZE=" + strconv.FormatInt(result.FileSize, 10),
		"BACKUP_CHECKSUM=" + result.Checksum,
		"BACKUP_VOLUME_NAME=" + strings.Join(volumeNames, ", "),
	}, log)
	return result, nil
}

// Restore downloads a snapshot archive, decompresses it, and restores it into
// the target database.
func (e *Engine) Restore(ctx context.Context, wo *WorkOrder, log Logger) error {
	log = loggerOrNop(log)
	if wo.Snapshot == nil {
		return fmt.Errorf("restore work order has no snapshot")
	}
	if wo.TargetServer == nil {
		return fmt.Errorf("restore work order has no target server")
	}
	started := time.Now()
	prov, err := providerFor(wo.TargetServer.Type)
	if err != nil {
		return err
	}
	workDir, err := e.mkdirTemp()
	if err != nil {
		return err
	}
	defer os.RemoveAll(workDir)

	comp := compressionOrDefault(wo.Snapshot.CompressionType)
	encryptionKey := wo.Snapshot.EncryptionKey
	if encryptionKey == "" {
		encryptionKey = e.BackupEncryptionKey
	}
	ext := model.DatabaseType(wo.Snapshot.DatabaseType).DumpExtension(wo.Snapshot.DumpFormat)
	archivePath := filepath.Join(workDir, "snapshot."+ext+"."+comp.Extension())
	logf(log, "info", "Downloading snapshot %s from volume: %s", wo.Snapshot.Filename, wo.Snapshot.Volume.Name)
	if err := GetFile(ctx, wo.Snapshot.Volume, wo.Snapshot.Filename, archivePath); err != nil {
		return fmt.Errorf("download failed: %w", err)
	}
	dumpPath := filepath.Join(workDir, "restore."+ext)
	logf(log, "info", "Decompressing snapshot with %s", comp)
	if err := e.decompressFile(ctx, archivePath, dumpPath, comp, encryptionKey); err != nil {
		return fmt.Errorf("decompress failed: %w", err)
	}
	_ = os.Remove(archivePath)

	target, closeTunnel, err := e.effectiveServer(ctx, *wo.TargetServer, log)
	if err != nil {
		return err
	}
	defer closeTunnel()

	targetDB := wo.TargetDatabaseName
	if targetDB == "" {
		targetDB = wo.Snapshot.DatabaseName
	}
	logf(log, "info", "Restoring %s database into %s", wo.Snapshot.DatabaseType, targetDB)
	if err := prov.restore(ctx, e, target, wo.Snapshot, wo.RestoreOptions, targetDB, dumpPath, log); err != nil {
		return fmt.Errorf("restore failed: %w", err)
	}
	logf(log, "success", "Restore completed successfully in %s", time.Since(started).Round(time.Millisecond))
	e.runPostScript(ctx, wo.PostRestoreScript, "post-restore-script", workDir, []string{
		"RESTORE_SERVER_ID=" + target.ID,
		"RESTORE_SERVER_NAME=" + target.Name,
		"RESTORE_DATABASE_NAME=" + targetDB,
		"RESTORE_DATABASE_TYPE=" + target.Type,
		"RESTORE_SOURCE_DATABASE=" + wo.Snapshot.DatabaseName,
		"RESTORE_SNAPSHOT_FILENAME=" + wo.Snapshot.Filename,
		"RESTORE_VOLUME_NAME=" + wo.Snapshot.Volume.Name,
	}, log)
	return nil
}

// Discover lists the databases available on a server. For path-identified
// engines (SQLite, Firebird) the configured names are returned.
func (e *Engine) Discover(ctx context.Context, wo *WorkOrder, log Logger) ([]string, error) {
	log = loggerOrNop(log)
	prov, err := providerFor(wo.Server.Type)
	if err != nil {
		return nil, err
	}
	dbType := model.DatabaseType(wo.Server.Type)
	if dbType.WholeInstance() {
		return []string{model.AllDatabasesName}, nil
	}
	if dbType.IdentifiesByPath() {
		return filterEmpty(wo.Backup.DatabaseNames), nil
	}
	sc, closeTunnel, err := e.effectiveServer(ctx, wo.Server, log)
	if err != nil {
		return nil, err
	}
	defer closeTunnel()
	return prov.listDatabases(ctx, e, sc, log)
}

// TestConnection probes a database server and returns a structured result.
// Configuration and client failures are reported in the TestResult; the error
// return is only for an unknown database type.
func (e *Engine) TestConnection(ctx context.Context, sc *ServerConfig, dbNames []string, log Logger) (TestResult, error) {
	log = loggerOrNop(log)
	prov, err := providerFor(sc.Type)
	if err != nil {
		return TestResult{Success: false, Message: err.Error()}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	started := time.Now()
	effective, closeTunnel, err := e.effectiveServer(ctx, *sc, log)
	if err != nil {
		return TestResult{Success: false, Message: err.Error(), DurationMs: time.Since(started).Milliseconds()}, nil
	}
	defer closeTunnel()
	result, err := prov.test(ctx, e, effective, dbNames, log)
	result.DurationMs = time.Since(started).Milliseconds()
	if err != nil {
		return TestResult{Success: false, Message: err.Error(), DurationMs: result.DurationMs}, nil
	}
	return result, nil
}

func filterEmpty(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func fileSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, fmt.Errorf("stat archive: %w", err)
	}
	return info.Size(), nil
}

func sha256File(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("open archive: %w", err)
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", fmt.Errorf("checksum archive: %w", err)
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func buildFilename(serverName, dbName, dumpExt, compExt, backupPath string, started time.Time) string {
	suffix := make([]byte, 3)
	_, _ = rand.Read(suffix)
	name := fmt.Sprintf("%s-%s-%s-%s.%s.%s",
		model.SanitizeFilenamePart(serverName),
		model.SanitizeFilenamePart(dbName),
		started.UTC().Format("2006-01-02-150405"),
		hex.EncodeToString(suffix),
		dumpExt, compExt,
	)
	prefix := strings.Trim(strings.ReplaceAll(backupPath, "\\", "/"), "/")
	if prefix == "" {
		return name
	}
	return path.Join(prefix, name)
}

func humanSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(bytes)/float64(div), "KMGTPE"[exp])
}
