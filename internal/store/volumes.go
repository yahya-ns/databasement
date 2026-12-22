package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"databasement/internal/model"
)

func cloneMap(in map[string]any) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (s *Store) encryptVolumeConfig(volumeType string, cfg map[string]any) (map[string]any, error) {
	out := cloneMap(cfg)
	for _, field := range model.VolumeType(volumeType).SensitiveFields() {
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

func (s *Store) decryptVolumeConfig(volumeType string, cfg map[string]any) (map[string]any, error) {
	out := cloneMap(cfg)
	for _, field := range model.VolumeType(volumeType).SensitiveFields() {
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

const volumeColumns = `v.id, v.organization_id, v.name, v.type, v.config, v.created_at, v.updated_at`

func (s *Store) scanVolume(row rowScanner) (*model.Volume, error) {
	v := &model.Volume{}
	var rawConfig string
	if err := row.Scan(&v.ID, &v.OrganizationID, &v.Name, &v.Type, &rawConfig, &v.CreatedAt, &v.UpdatedAt); err != nil {
		return nil, err
	}
	cfg := map[string]any{}
	if rawConfig != "" {
		if err := json.Unmarshal([]byte(rawConfig), &cfg); err != nil {
			return nil, fmt.Errorf("decode volume config: %w", err)
		}
	}
	decrypted, err := s.decryptVolumeConfig(v.Type, cfg)
	if err != nil {
		return nil, err
	}
	v.Config = decrypted
	return v, nil
}

func (s *Store) volumeStats(volumeID string) (usedBytes int64, snapshotCount int, err error) {
	err = s.db.QueryRow(`SELECT COALESCE(SUM(s.file_size), 0), COUNT(DISTINCT sf.snapshot_id)
		FROM snapshot_files sf JOIN snapshots s ON s.id = sf.snapshot_id
		WHERE sf.volume_id = ? AND sf.status = 'completed' AND sf.file_exists = 1`, volumeID).Scan(&usedBytes, &snapshotCount)
	return
}

// ListVolumes lists the volumes of an organization with usage stats.
func (s *Store) ListVolumes(orgID string) ([]model.Volume, error) {
	rows, err := s.db.Query(`SELECT `+volumeColumns+` FROM volumes v WHERE v.organization_id = ? ORDER BY v.name ASC`, orgID)
	if err != nil {
		return nil, err
	}
	var out []model.Volume
	for rows.Next() {
		v, err := s.scanVolume(rows)
		if err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, *v)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].UsedBytes, out[i].SnapshotCount, err = s.volumeStats(out[i].ID)
		if err != nil {
			return nil, err
		}
	}
	if out == nil {
		out = []model.Volume{}
	}
	return out, nil
}

// GetVolume loads a volume scoped to an organization.
func (s *Store) GetVolume(orgID, id string) (*model.Volume, error) {
	v, err := s.scanVolume(s.db.QueryRow(`SELECT `+volumeColumns+` FROM volumes v WHERE v.id = ? AND v.organization_id = ?`, id, orgID))
	if err != nil {
		return nil, err
	}
	v.UsedBytes, v.SnapshotCount, err = s.volumeStats(v.ID)
	return v, err
}

// FindVolume loads a volume by id without organization scoping.
func (s *Store) FindVolume(id string) (*model.Volume, error) {
	return s.scanVolume(s.db.QueryRow(`SELECT `+volumeColumns+` FROM volumes v WHERE v.id = ?`, id))
}

// CreateVolume inserts a volume, encrypting sensitive config fields.
func (s *Store) CreateVolume(vol *model.Volume) error {
	stored, err := s.encryptVolumeConfig(vol.Type, vol.Config)
	if err != nil {
		return err
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	now := model.Now()
	vol.ID = model.NewID()
	vol.CreatedAt, vol.UpdatedAt = now, now
	_, err = s.db.Exec(`INSERT INTO volumes (id, organization_id, name, type, config, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		vol.ID, vol.OrganizationID, vol.Name, vol.Type, string(data), now, now)
	return err
}

// UpdateVolume updates a volume's name, type (immutable) and config.
func (s *Store) UpdateVolume(vol *model.Volume) error {
	stored, err := s.encryptVolumeConfig(vol.Type, vol.Config)
	if err != nil {
		return err
	}
	data, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	now := model.Now()
	res, err := s.db.Exec(`UPDATE volumes SET name = ?, config = ?, updated_at = ? WHERE id = ? AND organization_id = ?`,
		vol.Name, string(data), now, vol.ID, vol.OrganizationID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	vol.UpdatedAt = now
	return nil
}

// VolumeUsedBytes returns the total size of completed snapshot files stored on
// a volume.
func (s *Store) VolumeUsedBytes(volumeID string) (int64, error) {
	used, _, err := s.volumeStats(volumeID)
	return used, err
}

// VolumeHasSnapshots reports whether any snapshot files are stored on a volume.
func (s *Store) VolumeHasSnapshots(volumeID string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM snapshot_files WHERE volume_id = ?`, volumeID).Scan(&n)
	return n > 0, err
}

// DeleteVolume removes a volume.
func (s *Store) DeleteVolume(orgID, id string) error {
	res, err := s.db.Exec(`DELETE FROM volumes WHERE id = ? AND organization_id = ?`, id, orgID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return sql.ErrNoRows
	}
	return nil
}
