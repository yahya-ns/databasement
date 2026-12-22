package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"databasement/internal/model"
)

type rowScanner interface {
	Scan(dest ...any) error
}

// ---- Agents ----

// CreateAgent inserts an agent row. tokenHash is the SHA-256 of the raw token.
func (s *Store) CreateAgent(orgID, name, tokenHash string) (*model.Agent, error) {
	now := model.Now()
	agent := &model.Agent{
		ID:             model.NewID(),
		OrganizationID: orgID,
		Name:           name,
		TokenHash:      tokenHash,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	_, err := s.db.Exec(`INSERT INTO agents (id, organization_id, name, token_hash, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)`,
		agent.ID, agent.OrganizationID, agent.Name, agent.TokenHash, now, now)
	if err != nil {
		return nil, err
	}
	return agent, nil
}

func scanAgent(row rowScanner) (*model.Agent, error) {
	a := &model.Agent{}
	var heartbeat sql.NullString
	var serverCount sql.NullInt64
	if err := row.Scan(&a.ID, &a.OrganizationID, &a.Name, &a.TokenHash, &a.Version, &a.CommitHash, &heartbeat, &a.CreatedAt, &a.UpdatedAt, &serverCount); err != nil {
		return nil, err
	}
	if heartbeat.Valid {
		a.LastHeartbeatAt = &heartbeat.String
	}
	a.ServerCount = int(serverCount.Int64)
	return a, nil
}

const agentColumns = `a.id, a.organization_id, a.name, a.token_hash, a.version, a.commit_hash, a.last_heartbeat_at, a.created_at, a.updated_at,
	(SELECT COUNT(*) FROM database_servers ds WHERE ds.agent_id = a.id)`

// ListAgents lists the agents of an organization with their server counts.
func (s *Store) ListAgents(orgID string) ([]model.Agent, error) {
	rows, err := s.db.Query(`SELECT `+agentColumns+` FROM agents a WHERE a.organization_id = ? ORDER BY a.name ASC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Agent{}
	for rows.Next() {
		a, err := scanAgent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// GetAgent loads an agent in an organization.
func (s *Store) GetAgent(orgID, id string) (*model.Agent, error) {
	return scanAgent(s.db.QueryRow(`SELECT `+agentColumns+` FROM agents a WHERE a.id = ? AND a.organization_id = ?`, id, orgID))
}

// GetAgentByTokenHash resolves an agent bearer token.
func (s *Store) GetAgentByTokenHash(hash string) (*model.Agent, error) {
	return scanAgent(s.db.QueryRow(`SELECT `+agentColumns+` FROM agents a WHERE a.token_hash = ?`, hash))
}

// DeleteAgent removes an agent; servers using it keep working locally.
func (s *Store) DeleteAgent(orgID, id string) error {
	res, err := s.db.Exec(`DELETE FROM agents WHERE id = ? AND organization_id = ?`, id, orgID)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// RenameAgent updates an agent's display name.
func (s *Store) RenameAgent(orgID, id, name string) error {
	res, err := s.db.Exec(`UPDATE agents SET name = ?, updated_at = ? WHERE id = ? AND organization_id = ?`,
		name, model.Now(), id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// UpdateAgentToken replaces the stored token hash.
func (s *Store) UpdateAgentToken(orgID, id, tokenHash string) error {
	res, err := s.db.Exec(`UPDATE agents SET token_hash = ?, updated_at = ? WHERE id = ? AND organization_id = ?`,
		tokenHash, model.Now(), id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// HeartbeatAgent records a heartbeat and reported version.
func (s *Store) HeartbeatAgent(id, version, commit string) error {
	now := model.Now()
	_, err := s.db.Exec(`UPDATE agents SET last_heartbeat_at = ?, version = ?, commit_hash = ?, updated_at = ? WHERE id = ?`,
		now, version, commit, now, id)
	return err
}

// ---- Database servers ----

const serverSelect = `SELECT s.id, s.organization_id, s.name, s.database_type, s.host, s.port, s.username, s.password,
	s.description, s.backups_enabled, s.agent_id, s.extra_config, s.ssh_host, s.ssh_port, s.ssh_username,
	s.ssh_password, s.ssh_private_key, s.created_at, s.updated_at, COALESCE(a.name, ''),
	s.notification_trigger, s.notification_channel_selection
	FROM database_servers s LEFT JOIN agents a ON a.id = s.agent_id`

func (s *Store) scanServer(row rowScanner) (*model.DatabaseServer, error) {
	srv := &model.DatabaseServer{}
	var password, extra, sshPassword, sshKey string
	var enabled int
	var agentID sql.NullString
	if err := row.Scan(&srv.ID, &srv.OrganizationID, &srv.Name, &srv.DatabaseType, &srv.Host, &srv.Port,
		&srv.Username, &password, &srv.Description, &enabled, &agentID, &extra, &srv.SSHHost, &srv.SSHPort,
		&srv.SSHUsername, &sshPassword, &sshKey, &srv.CreatedAt, &srv.UpdatedAt, &srv.AgentName,
		&srv.NotificationTrigger, &srv.NotificationChannelSelection); err != nil {
		return nil, err
	}
	if srv.NotificationTrigger == "" {
		srv.NotificationTrigger = string(model.NotificationTriggerFailure)
	}
	if srv.NotificationChannelSelection == "" {
		srv.NotificationChannelSelection = string(model.NotificationChannelSelectionAll)
	}
	srv.NotificationChannelIDs = []string{}
	if agentID.Valid {
		srv.AgentID = &agentID.String
	}
	srv.BackupsEnabled = enabled == 1
	srv.Password, _ = s.cipher.Decrypt(password)
	srv.SSHPassword, _ = s.cipher.Decrypt(sshPassword)
	srv.SSHPrivateKey, _ = s.cipher.Decrypt(sshKey)
	srv.HasPassword = srv.Password != ""
	srv.HasSSHPassword = srv.SSHPassword != ""
	srv.HasSSHPrivateKey = srv.SSHPrivateKey != ""
	srv.ExtraConfig = map[string]any{}
	if extra != "" {
		_ = json.Unmarshal([]byte(extra), &srv.ExtraConfig)
	}
	if srv.ExtraConfig == nil {
		srv.ExtraConfig = map[string]any{}
	}
	return srv, nil
}

func marshalMap(value map[string]any) string {
	if value == nil {
		return "{}"
	}
	data, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(data)
}

// CreateServerWithBackup inserts a database server and its default backup
// configuration in one transaction.
func (s *Store) CreateServerWithBackup(srv *model.DatabaseServer, backup *model.Backup, volumeIDs []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := model.Now()
	if srv.ID == "" {
		srv.ID = model.NewID()
	}
	password, err := s.cipher.Encrypt(srv.Password)
	if err != nil {
		return fmt.Errorf("encrypt password: %w", err)
	}
	sshPassword, err := s.cipher.Encrypt(srv.SSHPassword)
	if err != nil {
		return fmt.Errorf("encrypt ssh password: %w", err)
	}
	sshKey, err := s.cipher.Encrypt(srv.SSHPrivateKey)
	if err != nil {
		return fmt.Errorf("encrypt ssh key: %w", err)
	}
	srv.CreatedAt, srv.UpdatedAt = now, now
	if _, err := tx.Exec(`INSERT INTO database_servers (id, organization_id, name, database_type, host, port, username, password,
		description, backups_enabled, agent_id, extra_config, ssh_host, ssh_port, ssh_username, ssh_password, ssh_private_key,
		notification_trigger, notification_channel_selection, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		srv.ID, srv.OrganizationID, srv.Name, srv.DatabaseType, srv.Host, srv.Port, srv.Username, password,
		srv.Description, boolInt(srv.BackupsEnabled), srv.AgentID, marshalMap(srv.ExtraConfig), srv.SSHHost, srv.SSHPort,
		srv.SSHUsername, sshPassword, sshKey,
		defaultTrigger(srv.NotificationTrigger), defaultSelection(srv.NotificationChannelSelection), now, now); err != nil {
		return fmt.Errorf("insert server: %w", err)
	}
	if err := replaceServerChannelsTx(tx, srv.ID, srv.NotificationChannelIDs); err != nil {
		return err
	}
	if err := insertBackupTx(tx, backup, srv.ID, srv.OrganizationID, volumeIDs); err != nil {
		return err
	}
	return tx.Commit()
}

// UpdateServerWithBackup updates a server and its primary backup config.
func (s *Store) UpdateServerWithBackup(srv *model.DatabaseServer, backup *model.Backup, volumeIDs []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := model.Now()
	password, err := s.cipher.Encrypt(srv.Password)
	if err != nil {
		return fmt.Errorf("encrypt password: %w", err)
	}
	sshPassword, err := s.cipher.Encrypt(srv.SSHPassword)
	if err != nil {
		return fmt.Errorf("encrypt ssh password: %w", err)
	}
	sshKey, err := s.cipher.Encrypt(srv.SSHPrivateKey)
	if err != nil {
		return fmt.Errorf("encrypt ssh key: %w", err)
	}
	res, err := tx.Exec(`UPDATE database_servers SET name = ?, database_type = ?, host = ?, port = ?, username = ?, password = ?,
		description = ?, backups_enabled = ?, agent_id = ?, extra_config = ?, ssh_host = ?, ssh_port = ?, ssh_username = ?,
		ssh_password = ?, ssh_private_key = ?, notification_trigger = ?, notification_channel_selection = ?, updated_at = ?
		WHERE id = ? AND organization_id = ?`,
		srv.Name, srv.DatabaseType, srv.Host, srv.Port, srv.Username, password,
		srv.Description, boolInt(srv.BackupsEnabled), srv.AgentID, marshalMap(srv.ExtraConfig), srv.SSHHost, srv.SSHPort,
		srv.SSHUsername, sshPassword, sshKey,
		defaultTrigger(srv.NotificationTrigger), defaultSelection(srv.NotificationChannelSelection), now, srv.ID, srv.OrganizationID)
	if err != nil {
		return fmt.Errorf("update server: %w", err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	if err := replaceServerChannelsTx(tx, srv.ID, srv.NotificationChannelIDs); err != nil {
		return err
	}
	if backup != nil {
		if backup.ID == "" {
			if err := insertBackupTx(tx, backup, srv.ID, srv.OrganizationID, volumeIDs); err != nil {
				return err
			}
		} else {
			if err := updateBackupTx(tx, backup, volumeIDs); err != nil {
				return err
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	srv.UpdatedAt = now
	return nil
}

// GetServer loads a server in an organization with its primary backup config.
func (s *Store) GetServer(orgID, id string) (*model.DatabaseServer, error) {
	srv, err := s.scanServer(s.db.QueryRow(serverSelect+` WHERE s.id = ? AND s.organization_id = ?`, id, orgID))
	if err != nil {
		return nil, err
	}
	return s.enrichServer(srv)
}

// FindServer loads a server by id without organization scoping (internal use).
func (s *Store) FindServer(id string) (*model.DatabaseServer, error) {
	srv, err := s.scanServer(s.db.QueryRow(serverSelect+` WHERE s.id = ?`, id))
	if err != nil {
		return nil, err
	}
	return s.enrichServer(srv)
}

// ListServers lists servers of an organization with their backup summaries.
func (s *Store) ListServers(orgID string) ([]model.DatabaseServer, error) {
	rows, err := s.db.Query(serverSelect+` WHERE s.organization_id = ? ORDER BY s.name ASC`, orgID)
	if err != nil {
		return nil, err
	}
	var out []model.DatabaseServer
	for rows.Next() {
		srv, err := s.scanServer(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *srv)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		if _, err := s.enrichServer(&out[i]); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ListAllServers lists every server across organizations (internal use).
func (s *Store) ListAllServers() ([]model.DatabaseServer, error) {
	rows, err := s.db.Query(serverSelect)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.DatabaseServer{}
	for rows.Next() {
		srv, err := s.scanServer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *srv)
	}
	return out, rows.Err()
}

func defaultTrigger(value string) string {
	if value == "" {
		return string(model.NotificationTriggerFailure)
	}
	return value
}

func defaultSelection(value string) string {
	if value == "" {
		return string(model.NotificationChannelSelectionAll)
	}
	return value
}

func (s *Store) loadServerChannelIDs(srv *model.DatabaseServer) error {
	rows, err := s.db.Query(`SELECT notification_channel_id FROM database_server_notification_channels
		WHERE database_server_id = ? ORDER BY notification_channel_id ASC`, srv.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	srv.NotificationChannelIDs = ids
	return nil
}

// enrichServer attaches the primary backup config, latest snapshot and counts.
func (s *Store) enrichServer(srv *model.DatabaseServer) (*model.DatabaseServer, error) {
	if err := s.loadServerChannelIDs(srv); err != nil {
		return nil, err
	}
	backup, err := s.PrimaryBackup(srv.ID)
	if err != nil && !IsNotFound(err) {
		return nil, err
	}
	srv.Backup = backup

	var snapshotCount, backupCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM snapshots WHERE database_server_id = ?`, srv.ID).Scan(&snapshotCount); err != nil {
		return nil, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM backups WHERE database_server_id = ?`, srv.ID).Scan(&backupCount); err != nil {
		return nil, err
	}
	srv.SnapshotCount = snapshotCount
	srv.BackupCount = backupCount

	latest, err := s.scanSnapshot(s.db.QueryRow(snapshotSelect+` WHERE snap.database_server_id = ? ORDER BY snap.created_at DESC LIMIT 1`, srv.ID))
	if err == nil {
		srv.LatestSnapshot = latest
	} else if !IsNotFound(err) {
		return nil, err
	}
	return srv, nil
}

// DeleteServer removes a server; backups cascade and snapshots remain.
func (s *Store) DeleteServer(orgID, id string) error {
	res, err := s.db.Exec(`DELETE FROM database_servers WHERE id = ? AND organization_id = ?`, id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// BackupUsesVolume reports whether any backup configuration references a volume.
func (s *Store) BackupUsesVolume(volumeID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM backup_volumes WHERE volume_id = ?`, volumeID).Scan(&n)
	return n > 0, err
}

// ServerExistsByName reports whether a server with the given name exists (for
// friendly validation errors).
func (s *Store) ServerExistsByName(orgID, name string, excludeID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM database_servers WHERE organization_id = ? AND name = ? AND id != ?`,
		orgID, strings.TrimSpace(name), excludeID).Scan(&n)
	return n > 0, err
}
