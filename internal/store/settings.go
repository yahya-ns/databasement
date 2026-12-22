package store

import (
	"database/sql"
	"errors"
	"strconv"

	"databasement/internal/model"
)

// GetSetting loads a raw setting value. The boolean reports whether a row
// exists for the key.
func (s *Store) GetSetting(key string) (string, bool, error) {
	var value string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key = ?`, key).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return value, true, nil
}

// SetSetting inserts or updates a setting value.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		key, value, model.Now())
	return err
}

// ApplicationSettings resolves the runtime application settings, falling back
// to defaults for keys without a stored row.
func (s *Store) ApplicationSettings() (model.ApplicationSettings, error) {
	settings := model.DefaultApplicationSettings()
	raw, ok, err := s.GetSetting(model.SettingAdminerEnabled)
	if err != nil {
		return settings, err
	}
	if ok {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			settings.AdminerEnabled = parsed
		}
	}
	return settings, nil
}

// UpdateApplicationSettings persists the runtime application settings.
func (s *Store) UpdateApplicationSettings(settings model.ApplicationSettings) error {
	return s.SetSetting(model.SettingAdminerEnabled, strconv.FormatBool(settings.AdminerEnabled))
}
