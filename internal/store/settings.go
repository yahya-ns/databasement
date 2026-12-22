package store

import (
	"database/sql"
	"errors"
	"strconv"
	"strings"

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

// BackupSettings resolves the global backup job, verification and hook script
// settings, falling back to defaults for keys without a stored row.
func (s *Store) BackupSettings() (model.BackupSettings, error) {
	settings := model.DefaultBackupSettings()
	intSetting := func(key string, dest *int, allowZero bool) error {
		raw, ok, err := s.GetSetting(key)
		if err != nil || !ok {
			return err
		}
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return nil
		}
		if parsed > 0 || (allowZero && parsed == 0) {
			*dest = parsed
		}
		return nil
	}
	if err := intSetting(model.SettingJobTries, &settings.JobTries, false); err != nil {
		return settings, err
	}
	if err := intSetting(model.SettingJobTimeout, &settings.JobTimeout, false); err != nil {
		return settings, err
	}
	if err := intSetting(model.SettingJobBackoff, &settings.JobBackoff, true); err != nil {
		return settings, err
	}
	if raw, ok, err := s.GetSetting(model.SettingVerifyFiles); err != nil {
		return settings, err
	} else if ok {
		if parsed, err := strconv.ParseBool(raw); err == nil {
			settings.VerifyFiles = parsed
		}
	}
	if raw, ok, err := s.GetSetting(model.SettingVerifyFilesCron); err != nil {
		return settings, err
	} else if ok && strings.TrimSpace(raw) != "" {
		settings.VerifyFilesCron = strings.TrimSpace(raw)
	}
	if raw, ok, err := s.GetSetting(model.SettingPostBackupScript); err != nil {
		return settings, err
	} else if ok {
		settings.PostBackupScript = raw
	}
	if raw, ok, err := s.GetSetting(model.SettingPostRestoreScript); err != nil {
		return settings, err
	} else if ok {
		settings.PostRestoreScript = raw
	}
	return settings, nil
}

// UpdateBackupSettings persists the global backup job, verification and hook
// script settings.
func (s *Store) UpdateBackupSettings(settings model.BackupSettings) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := model.Now()
	entries := []struct{ key, value string }{
		{model.SettingJobTries, strconv.Itoa(settings.JobTries)},
		{model.SettingJobTimeout, strconv.Itoa(settings.JobTimeout)},
		{model.SettingJobBackoff, strconv.Itoa(settings.JobBackoff)},
		{model.SettingVerifyFiles, strconv.FormatBool(settings.VerifyFiles)},
		{model.SettingVerifyFilesCron, settings.VerifyFilesCron},
		{model.SettingPostBackupScript, settings.PostBackupScript},
		{model.SettingPostRestoreScript, settings.PostRestoreScript},
	}
	for _, entry := range entries {
		if _, err := tx.Exec(`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
			ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
			entry.key, entry.value, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}
