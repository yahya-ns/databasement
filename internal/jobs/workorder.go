// Package jobs runs backup, restore and discovery work: an embedded worker
// pool for local jobs, the scheduler loop, retention cleanup and the job
// building helpers shared with agents through the API.
package jobs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"databasement/internal/engine"
	"databasement/internal/model"
	"databasement/internal/store"
)

// Sentinel errors returned by job operations.
var (
	ErrLocked        = errors.New("snapshot is locked")
	ErrJobInProgress = errors.New("snapshot backup job is still in progress")
	ErrNoFile        = errors.New("no snapshot file is available")
	ErrJobNotRunning = errors.New("job is not running")
	ErrForbidden     = errors.New("forbidden")
)

// ValidationError marks input the caller can fix (mapped to HTTP 422).
type ValidationError struct {
	Message string
}

func (e *ValidationError) Error() string { return e.Message }

// IsValidation reports whether err is a ValidationError.
func IsValidation(err error) bool {
	var v *ValidationError
	return errors.As(err, &v)
}

func validationf(format string, args ...any) error {
	return &ValidationError{Message: fmt.Sprintf(format, args...)}
}

// ServerConfig converts a stored database server to its runtime config.
func ServerConfig(srv *model.DatabaseServer) engine.ServerConfig {
	sc := engine.ServerConfig{
		ID:       srv.ID,
		Name:     srv.Name,
		Type:     srv.DatabaseType,
		Host:     srv.Host,
		Port:     srv.Port,
		Username: srv.Username,
		Password: srv.Password,
		Extra:    srv.ExtraConfig,
	}
	if sc.Port <= 0 {
		sc.Port = model.DatabaseType(srv.DatabaseType).DefaultPort()
	}
	if sc.Extra == nil {
		sc.Extra = map[string]any{}
	}
	if srv.SSHConfigured() {
		port := srv.SSHPort
		if port <= 0 {
			port = 22
		}
		sc.SSH = &engine.SSHConfig{
			Host:       srv.SSHHost,
			Port:       port,
			Username:   srv.SSHUsername,
			Password:   srv.SSHPassword,
			PrivateKey: srv.SSHPrivateKey,
		}
	}
	return sc
}

// BackupConfig converts a stored backup to its runtime config.
func BackupConfig(b *model.Backup) engine.BackupConfig {
	return engine.BackupConfig{
		ID:                     b.ID,
		Path:                   b.Path,
		CompressionType:        b.CompressionType,
		CompressionLevel:       b.CompressionLevel,
		ExcludedTables:         b.ExcludedTables,
		DatabaseSelectionMode:  b.DatabaseSelectionMode,
		DatabaseNames:          b.DatabaseNames,
		DatabaseIncludePattern: b.DatabaseIncludePattern,
	}
}

// VolumeConfig converts a stored volume to its runtime config.
func VolumeConfig(v *model.Volume) engine.VolumeConfig {
	return engine.VolumeConfig{ID: v.ID, Name: v.Name, Type: v.Type, Config: v.Config}
}

func (s *Service) backupVolumeConfigs(volumes []model.Volume) ([]engine.VolumeConfig, error) {
	out := make([]engine.VolumeConfig, 0, len(volumes))
	for i := range volumes {
		vc := VolumeConfig(&volumes[i])
		used, err := s.store.VolumeUsedBytes(volumes[i].ID)
		if err != nil {
			return nil, err
		}
		vc.UsedBytes = &used
		out = append(out, vc)
	}
	return out, nil
}

// FilterPattern filters database names with a case-insensitive regular
// expression, mirroring the original include-pattern behaviour.
func FilterPattern(names []string, pattern string) ([]string, error) {
	if strings.TrimSpace(pattern) == "" {
		return nil, validationf("Database include pattern is required for pattern mode.")
	}
	re, err := regexp.Compile("(?i)" + pattern)
	if err != nil {
		return nil, validationf("Invalid database include pattern: %v", err)
	}
	out := []string{}
	for _, name := range names {
		if name != "" && re.MatchString(name) {
			out = append(out, name)
		}
	}
	return out, nil
}

func filterNames(names []string) []string {
	out := make([]string, 0, len(names))
	seen := map[string]bool{}
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

// BuildBackupWorkOrder builds the engine work order for a backup job.
func (s *Service) BuildBackupWorkOrder(job *model.Job) (*engine.WorkOrder, error) {
	if job.DatabaseServerID == nil || *job.DatabaseServerID == "" {
		return nil, fmt.Errorf("backup job has no database server")
	}
	if job.BackupID == nil || *job.BackupID == "" {
		return nil, fmt.Errorf("backup job has no backup configuration")
	}
	srv, err := s.store.FindServer(*job.DatabaseServerID)
	if err != nil {
		return nil, fmt.Errorf("load database server: %w", err)
	}
	backup, err := s.store.FindBackup(*job.BackupID)
	if err != nil {
		return nil, fmt.Errorf("load backup configuration: %w", err)
	}
	dbName := job.DatabaseName
	if dbName == "" {
		dbName = model.AllDatabasesName
	}
	settings, err := s.store.BackupSettings()
	if err != nil {
		return nil, fmt.Errorf("load backup settings: %w", err)
	}
	volumes, err := s.backupVolumeConfigs(backup.Volumes)
	if err != nil {
		return nil, fmt.Errorf("load volume usage: %w", err)
	}
	backupCfg := BackupConfig(backup)
	if backupCfg.CompressionType == string(model.CompressionEncrypted) {
		backupCfg.EncryptionKey = s.engine.BackupEncryptionKey
	}
	return &engine.WorkOrder{
		JobID:            job.ID,
		Kind:             model.JobKindBackup,
		DatabaseName:     dbName,
		Server:           ServerConfig(srv),
		Backup:           backupCfg,
		Volumes:          volumes,
		BackupID:         backup.ID,
		PostBackupScript: settings.PostBackupScript,
	}, nil
}

// pickSnapshotVolume chooses the stored copy of a snapshot to restore from.
// Agent-backed targets cannot read volumes that only exist on the server, so
// a non-local copy is preferred for them.
func (s *Service) pickSnapshotVolume(snap *model.Snapshot, target *model.DatabaseServer) (*model.Volume, error) {
	var fallback *model.Volume
	for _, f := range snap.Files {
		if f.VolumeID == nil || !f.FileExists || f.Status != "completed" {
			continue
		}
		vol, err := s.store.FindVolume(*f.VolumeID)
		if err != nil {
			continue
		}
		if target.AgentID != nil && vol.Type == string(model.VolumeLocal) {
			if fallback == nil {
				fallback = vol
			}
			continue
		}
		return vol, nil
	}
	if fallback != nil {
		return nil, validationf("Restoring to an agent-backed server requires a snapshot stored on a non-local volume.")
	}
	return nil, ErrNoFile
}

// BuildRestoreWorkOrder builds the engine work order for a restore job.
func (s *Service) BuildRestoreWorkOrder(job *model.Job) (*engine.WorkOrder, error) {
	var payload model.JobPayload
	if job.Payload != "" {
		if err := json.Unmarshal([]byte(job.Payload), &payload); err != nil {
			return nil, fmt.Errorf("decode restore payload: %w", err)
		}
	}
	if payload.SnapshotID == "" {
		return nil, fmt.Errorf("restore job has no snapshot")
	}
	if payload.TargetServerID == "" {
		return nil, fmt.Errorf("restore job has no target server")
	}
	snap, err := s.store.FindSnapshot(payload.SnapshotID)
	if err != nil {
		return nil, fmt.Errorf("load snapshot: %w", err)
	}
	target, err := s.store.FindServer(payload.TargetServerID)
	if err != nil {
		return nil, fmt.Errorf("load target server: %w", err)
	}
	vol, err := s.pickSnapshotVolume(snap, target)
	if err != nil {
		return nil, err
	}
	dumpFormat, _ := snap.Metadata["dump_format"].(string)
	targetDB := payload.TargetDatabaseName
	if targetDB == "" {
		targetDB = snap.DatabaseName
	}
	ref := &engine.SnapshotRef{
		Filename:        snap.Filename,
		CompressionType: snap.CompressionType,
		DatabaseType:    snap.DatabaseType,
		DatabaseName:    snap.DatabaseName,
		DumpFormat:      dumpFormat,
		Volume:          VolumeConfig(vol),
	}
	if privileged, ok := snap.Metadata["dump_privileges"].(bool); ok {
		ref.DumpPrivileges = privileged
	}
	if ref.CompressionType == string(model.CompressionEncrypted) {
		ref.EncryptionKey = s.engine.BackupEncryptionKey
	}
	targetCfg := ServerConfig(target)
	settings, err := s.store.BackupSettings()
	if err != nil {
		return nil, fmt.Errorf("load backup settings: %w", err)
	}
	return &engine.WorkOrder{
		JobID:              job.ID,
		Kind:               model.JobKindRestore,
		DatabaseName:       targetDB,
		TargetDatabaseName: targetDB,
		Server:             targetCfg,
		TargetServer:       &targetCfg,
		Snapshot:           ref,
		RestoreOptions:     payload.Options.Normalize(),
		BackupID:           "",
		PostRestoreScript:  settings.PostRestoreScript,
	}, nil
}

// CleanupPayloadFile is one snapshot copy a cleanup job removes.
type CleanupPayloadFile struct {
	ID       string `json:"id"`
	VolumeID string `json:"volume_id"`
}

// CleanupJobPayload is stored in backup_jobs.payload for cleanup jobs.
type CleanupJobPayload struct {
	Filename   string               `json:"filename"`
	ServerName string               `json:"server_name"`
	Files      []CleanupPayloadFile `json:"files"`
}

// BuildCleanupWorkOrder builds the engine work order for a cleanup job.
func (s *Service) BuildCleanupWorkOrder(job *model.Job) (*engine.WorkOrder, error) {
	var payload CleanupJobPayload
	if job.Payload != "" {
		if err := json.Unmarshal([]byte(job.Payload), &payload); err != nil {
			return nil, fmt.Errorf("decode cleanup payload: %w", err)
		}
	}
	if payload.Filename == "" {
		return nil, fmt.Errorf("cleanup job has no filename")
	}
	order := &engine.CleanupOrder{Filename: payload.Filename, ServerName: payload.ServerName, Files: []engine.CleanupFile{}}
	for _, file := range payload.Files {
		vol, err := s.store.FindVolume(file.VolumeID)
		if err != nil {
			return nil, fmt.Errorf("load volume for cleanup: %w", err)
		}
		order.Files = append(order.Files, engine.CleanupFile{ID: file.ID, Volume: VolumeConfig(vol)})
	}
	return &engine.WorkOrder{JobID: job.ID, Kind: model.JobKindCleanup, Cleanup: order}, nil
}

// BuildDiscoverWorkOrder builds the engine work order for a discovery job.
func (s *Service) BuildDiscoverWorkOrder(job *model.Job) (*engine.WorkOrder, error) {
	if job.DatabaseServerID == nil || *job.DatabaseServerID == "" {
		return nil, fmt.Errorf("discover job has no database server")
	}
	srv, err := s.store.FindServer(*job.DatabaseServerID)
	if err != nil {
		return nil, fmt.Errorf("load database server: %w", err)
	}
	var backup *model.Backup
	if job.BackupID != nil && *job.BackupID != "" {
		backup, err = s.store.FindBackup(*job.BackupID)
	} else {
		backup, err = s.store.PrimaryBackup(srv.ID)
	}
	if err != nil {
		if !store.IsNotFound(err) {
			return nil, fmt.Errorf("load backup configuration: %w", err)
		}
		backup = &model.Backup{DatabaseSelectionMode: "all"}
	}
	return &engine.WorkOrder{
		JobID:  job.ID,
		Kind:   model.JobKindDiscover,
		Server: ServerConfig(srv),
		Backup: BackupConfig(backup),
	}, nil
}

// DiscoverDatabases lists the databases on a server using an ad-hoc server
// and backup configuration (used by the form's Discover button). Agent-backed
// servers are discovered during a backup run instead.
func (s *Service) DiscoverDatabases(ctx context.Context, sc engine.ServerConfig, bc engine.BackupConfig) ([]string, error) {
	wo := &engine.WorkOrder{Kind: model.JobKindDiscover, Server: sc, Backup: bc}
	names, err := s.engine.Discover(ctx, wo, nil)
	if err != nil {
		return nil, err
	}
	if names == nil {
		names = []string{}
	}
	return names, nil
}

// TriggerBackup creates the job(s) needed to run a backup configuration. For
// agent-backed servers in all/pattern mode this creates a single discover job
// whose acknowledgement spawns the per-database backup jobs.
func (s *Service) TriggerBackup(ctx context.Context, orgID, backupID string, triggeredBy *int64, source string) ([]model.Job, error) {
	if source != "scheduled" {
		source = "manual"
	}
	backup, err := s.store.GetBackup(orgID, backupID)
	if err != nil {
		return nil, err
	}
	return s.triggerBackupConfig(ctx, backup, triggeredBy, source)
}

func (s *Service) triggerBackupConfig(ctx context.Context, backup *model.Backup, triggeredBy *int64, source string) ([]model.Job, error) {
	if source != "scheduled" {
		source = "manual"
	}
	orgID := backup.OrganizationID
	srv, err := s.store.GetServer(orgID, backup.DatabaseServerID)
	if err != nil {
		return nil, err
	}
	dbType := model.DatabaseType(srv.DatabaseType)
	serverCfg := ServerConfig(srv)
	backupCfg := BackupConfig(backup)

	var names []string
	discover := false
	switch backup.DatabaseSelectionMode {
	case "selected":
		names = filterNames(backup.DatabaseNames)
		if dbType == model.DatabaseRedis {
			names = []string{model.AllDatabasesName}
		}
	case "pattern":
		if strings.TrimSpace(backup.DatabaseIncludePattern) == "" {
			return nil, validationf("Database include pattern is required when selection mode is pattern.")
		}
		switch {
		case dbType.IdentifiesByPath():
			names, err = FilterPattern(filterNames(backup.DatabaseNames), backup.DatabaseIncludePattern)
		case dbType.WholeInstance():
			names = []string{model.AllDatabasesName}
		case srv.AgentID != nil:
			discover = true
		default:
			all, derr := s.engine.Discover(ctx, &engine.WorkOrder{Kind: model.JobKindDiscover, Server: serverCfg, Backup: backupCfg}, nil)
			if derr != nil {
				return nil, fmt.Errorf("list databases: %w", derr)
			}
			names, err = FilterPattern(all, backup.DatabaseIncludePattern)
		}
	case "all", "":
		switch {
		case dbType.IdentifiesByPath():
			names = filterNames(backup.DatabaseNames)
		case dbType.WholeInstance():
			names = []string{model.AllDatabasesName}
		case srv.AgentID != nil:
			discover = true
		default:
			names, err = s.engine.Discover(ctx, &engine.WorkOrder{Kind: model.JobKindDiscover, Server: serverCfg, Backup: backupCfg}, nil)
		}
	default:
		return nil, validationf("Invalid database selection mode: %s", backup.DatabaseSelectionMode)
	}
	if err != nil {
		return nil, err
	}
	if discover {
		job := &model.Job{
			OrganizationID:    orgID,
			DatabaseServerID:  &srv.ID,
			BackupID:          &backup.ID,
			Kind:              model.JobKindDiscover,
			TriggerSource:     source,
			DatabaseName:      strings.TrimSpace(backup.DatabaseIncludePattern),
			AgentID:           srv.AgentID,
			TriggeredByUserID: triggeredBy,
		}
		if err := s.store.CreateJob(job); err != nil {
			return nil, err
		}
		s.wakeWorkers()
		return []model.Job{*job}, nil
	}
	names = filterNames(names)
	if len(names) == 0 {
		return nil, validationf("No database on the server matches this backup configuration.")
	}
	created := make([]model.Job, 0, len(names))
	for _, name := range names {
		job := &model.Job{
			OrganizationID:    orgID,
			DatabaseServerID:  &srv.ID,
			BackupID:          &backup.ID,
			Kind:              model.JobKindBackup,
			TriggerSource:     source,
			DatabaseName:      name,
			AgentID:           srv.AgentID,
			TriggeredByUserID: triggeredBy,
		}
		if err := s.store.CreateJob(job); err != nil {
			return created, err
		}
		created = append(created, *job)
	}
	if srv.AgentID == nil {
		s.wakeWorkers()
	}
	return created, nil
}

// RestorePreview reports whether a snapshot can be restored onto a target and
// which options apply, used by the restore form and compatibility endpoint.
type RestorePreview struct {
	Compatible          bool     `json:"compatible"`
	Errors              []string `json:"errors"`
	Warnings            []string `json:"warnings"`
	TargetDatabase      string   `json:"target_database"`
	CanForceDatabase    bool     `json:"can_force_database"`
	CanOwnerUser        bool     `json:"can_owner_user"`
	CanParallelRestore  bool     `json:"can_parallel_restore"`
	PreservesPrivileges bool     `json:"preserves_privileges"`
	CustomFormat        bool     `json:"custom_format"`
	OwnershipStatements []string `json:"ownership_statements,omitempty"`
}

// PreviewRestore validates compatibility of a snapshot and target server.
func (s *Service) PreviewRestore(orgID, snapshotID, targetServerID, targetDatabase string, options model.RestoreOptions) (*RestorePreview, error) {
	snap, err := s.store.GetSnapshot(orgID, snapshotID)
	if err != nil {
		return nil, err
	}
	target, err := s.store.GetServer(orgID, targetServerID)
	if err != nil {
		return nil, err
	}
	options = options.Normalize()
	targetDB := strings.TrimSpace(targetDatabase)
	if targetDB == "" {
		targetDB = snap.DatabaseName
	}
	preview := &RestorePreview{
		Errors:              []string{},
		Warnings:            []string{},
		TargetDatabase:      targetDB,
		CanForceDatabase:    snap.DatabaseType == string(model.DatabasePostgres) || snap.DatabaseType == string(model.DatabaseMySQL),
		CanOwnerUser:        snap.DatabaseType == string(model.DatabasePostgres),
		PreservesPrivileges: snap.Metadata["dump_privileges"] == true,
		CustomFormat:        snap.DatabaseType == string(model.DatabasePostgres) && snap.Metadata["dump_format"] == "custom",
	}
	preview.CanParallelRestore = preview.CustomFormat
	snapType := model.DatabaseType(snap.DatabaseType)
	if !snapType.SupportsRestore() {
		preview.Errors = append(preview.Errors, fmt.Sprintf("Automated restore is not supported for %s.", snapType.Label()))
	}
	if snap.DatabaseType != target.DatabaseType {
		preview.Errors = append(preview.Errors, fmt.Sprintf("Snapshot database type (%s) does not match the target server type (%s).", snap.DatabaseType, target.DatabaseType))
	}
	if !snapType.IdentifiesByPath() && strings.TrimSpace(targetDB) != "" && !model.ValidIdentifier(targetDB) {
		preview.Errors = append(preview.Errors, "Target database name may only contain letters, digits and underscores.")
	}
	if _, err := s.pickSnapshotVolume(snap, target); err != nil {
		preview.Errors = append(preview.Errors, err.Error())
	}
	if options.ForceDatabase && !preview.CanForceDatabase {
		preview.Warnings = append(preview.Warnings, "Drop and recreate is only supported for MySQL/MariaDB and PostgreSQL targets.")
	}
	if options.OwnerUser != "" && !preview.CanOwnerUser {
		preview.Warnings = append(preview.Warnings, "Ownership transfer only applies to PostgreSQL targets.")
	}
	if options.ParallelRestore && !preview.CanParallelRestore {
		preview.Warnings = append(preview.Warnings, "Parallel restore only applies to PostgreSQL custom-format snapshots.")
	}
	if options.ForceDatabase && snap.DatabaseType == string(model.DatabasePostgres) {
		if targetDB == postgresConnectionDatabase(target) {
			preview.Errors = append(preview.Errors, fmt.Sprintf("Cannot recreate database %q: it is also the connection database this server connects through.", targetDB))
		}
	}
	if len(options.OwnerUser) > 255 {
		preview.Errors = append(preview.Errors, "Owner user may be at most 255 characters.")
	}
	if preview.CanOwnerUser && options.OwnerUser != "" && len(options.OwnerUser) <= 255 {
		preview.OwnershipStatements = engine.PostgresOwnershipStatements(targetDB, options.OwnerUser, preview.PreservesPrivileges)
	}
	preview.Compatible = len(preview.Errors) == 0
	return preview, nil
}

func postgresConnectionDatabase(srv *model.DatabaseServer) string {
	if db, ok := srv.ExtraConfig["connection_database"].(string); ok && strings.TrimSpace(db) != "" {
		return strings.TrimSpace(db)
	}
	return "postgres"
}

// CreateRestoreJob validates a restore request and enqueues a restore job with
// default options.
func (s *Service) CreateRestoreJob(orgID, snapshotID, targetServerID, targetDatabase string, triggeredBy *int64) (*model.Job, error) {
	return s.CreateRestoreJobWithOptions(orgID, snapshotID, targetServerID, targetDatabase, triggeredBy, model.RestoreOptions{})
}

// CreateRestoreJobWithOptions validates a restore request, records the restore
// history row and enqueues the restore job.
func (s *Service) CreateRestoreJobWithOptions(orgID, snapshotID, targetServerID, targetDatabase string, triggeredBy *int64, options model.RestoreOptions) (*model.Job, error) {
	options = options.Normalize()
	preview, err := s.PreviewRestore(orgID, snapshotID, targetServerID, targetDatabase, options)
	if err != nil {
		return nil, err
	}
	if !preview.Compatible {
		return nil, validationf("%s", preview.Errors[0])
	}
	snap, err := s.store.GetSnapshot(orgID, snapshotID)
	if err != nil {
		return nil, err
	}
	target, err := s.store.GetServer(orgID, targetServerID)
	if err != nil {
		return nil, err
	}
	targetDatabase = preview.TargetDatabase
	payload, _ := json.Marshal(model.JobPayload{
		SnapshotID:         snap.ID,
		TargetServerID:     target.ID,
		TargetDatabaseName: targetDatabase,
		Options:            options,
	})
	job := &model.Job{
		OrganizationID:    orgID,
		DatabaseServerID:  &target.ID,
		Kind:              model.JobKindRestore,
		TriggerSource:     "manual",
		DatabaseName:      targetDatabase,
		AgentID:           target.AgentID,
		Payload:           string(payload),
		TriggeredByUserID: triggeredBy,
	}
	restore := &model.Restore{
		OrganizationID:    orgID,
		SnapshotID:        &snap.ID,
		TargetServerID:    &target.ID,
		TargetDatabase:    targetDatabase,
		Options:           options,
		TriggeredByUserID: triggeredBy,
	}
	if err := s.store.CreateRestoreWithJob(job, restore); err != nil {
		return nil, err
	}
	if target.AgentID == nil {
		s.wakeWorkers()
	}
	return job, nil
}
