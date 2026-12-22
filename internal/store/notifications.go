package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"databasement/internal/model"
)

func (s *Store) encryptChannelConfig(channelType string, cfg map[string]any) (map[string]any, error) {
	out := cloneMap(cfg)
	for _, field := range model.NotificationChannelType(channelType).SensitiveFields() {
		if value, ok := out[field].(string); ok && value != "" {
			enc, err := s.cipher.Encrypt(value)
			if err != nil {
				return nil, err
			}
			out[field] = enc
		}
	}
	return out, nil
}

func (s *Store) decryptChannelConfig(channelType string, cfg map[string]any) (map[string]any, error) {
	out := cloneMap(cfg)
	for _, field := range model.NotificationChannelType(channelType).SensitiveFields() {
		if value, ok := out[field].(string); ok && value != "" {
			dec, err := s.cipher.Decrypt(value)
			if err != nil {
				return nil, err
			}
			out[field] = dec
		}
	}
	return out, nil
}

const notificationChannelColumns = `c.id, c.organization_id, c.name, c.type, c.config, c.enabled, c.created_at, c.updated_at`

func (s *Store) scanNotificationChannel(row rowScanner) (*model.NotificationChannel, error) {
	c := &model.NotificationChannel{}
	var rawConfig string
	var enabled int
	if err := row.Scan(&c.ID, &c.OrganizationID, &c.Name, &c.Type, &rawConfig, &enabled, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	c.Enabled = enabled == 1
	cfg := map[string]any{}
	if rawConfig != "" {
		if err := json.Unmarshal([]byte(rawConfig), &cfg); err != nil {
			return nil, fmt.Errorf("decode notification channel config: %w", err)
		}
	}
	decrypted, err := s.decryptChannelConfig(c.Type, cfg)
	if err != nil {
		return nil, err
	}
	c.Config = decrypted
	return c, nil
}

// ListNotificationChannels lists the notification channels of an organization.
func (s *Store) ListNotificationChannels(orgID string) ([]model.NotificationChannel, error) {
	rows, err := s.db.Query(`SELECT `+notificationChannelColumns+` FROM notification_channels c
		WHERE c.organization_id = ? ORDER BY c.name ASC`, orgID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.NotificationChannel{}
	for rows.Next() {
		c, err := s.scanNotificationChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// GetNotificationChannel loads a channel scoped to an organization.
func (s *Store) GetNotificationChannel(orgID, id string) (*model.NotificationChannel, error) {
	return s.scanNotificationChannel(s.db.QueryRow(`SELECT `+notificationChannelColumns+` FROM notification_channels c
		WHERE c.id = ? AND c.organization_id = ?`, id, orgID))
}

// CreateNotificationChannel inserts a channel with encrypted sensitive fields.
func (s *Store) CreateNotificationChannel(c *model.NotificationChannel) error {
	stored, err := s.encryptChannelConfig(c.Type, c.Config)
	if err != nil {
		return err
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	now := model.Now()
	c.ID = model.NewID()
	c.CreatedAt, c.UpdatedAt = now, now
	_, err = s.db.Exec(`INSERT INTO notification_channels (id, organization_id, name, type, config, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.OrganizationID, c.Name, c.Type, string(data), boolInt(c.Enabled), now, now)
	return err
}

// UpdateNotificationChannel updates a channel's name, config and enabled flag.
func (s *Store) UpdateNotificationChannel(c *model.NotificationChannel) error {
	stored, err := s.encryptChannelConfig(c.Type, c.Config)
	if err != nil {
		return err
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	now := model.Now()
	res, err := s.db.Exec(`UPDATE notification_channels SET name = ?, config = ?, enabled = ?, updated_at = ?
		WHERE id = ? AND organization_id = ?`,
		c.Name, string(data), boolInt(c.Enabled), now, c.ID, c.OrganizationID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	c.UpdatedAt = now
	return nil
}

// DeleteNotificationChannel removes a channel.
func (s *Store) DeleteNotificationChannel(orgID, id string) error {
	res, err := s.db.Exec(`DELETE FROM notification_channels WHERE id = ? AND organization_id = ?`, id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}

// ListServerNotificationChannels lists the channels attached to a server.
func (s *Store) ListServerNotificationChannels(serverID string) ([]model.NotificationChannel, error) {
	rows, err := s.db.Query(`SELECT `+notificationChannelColumns+` FROM notification_channels c
		JOIN database_server_notification_channels dsnc ON dsnc.notification_channel_id = c.id
		WHERE dsnc.database_server_id = ? ORDER BY c.name ASC`, serverID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.NotificationChannel{}
	for rows.Next() {
		c, err := s.scanNotificationChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

func replaceServerChannelsTx(tx *sql.Tx, serverID string, channelIDs []string) error {
	if _, err := tx.Exec(`DELETE FROM database_server_notification_channels WHERE database_server_id = ?`, serverID); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, id := range channelIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if _, err := tx.Exec(`INSERT OR IGNORE INTO database_server_notification_channels (database_server_id, notification_channel_id) VALUES (?, ?)`,
			serverID, id); err != nil {
			return fmt.Errorf("attach notification channel: %w", err)
		}
	}
	return nil
}
