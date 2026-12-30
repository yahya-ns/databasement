package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"databasement/internal/cryptox"
	"databasement/internal/model"
)

// ReencryptColumnReport reports the encryption state of one stored secret
// column or JSON config table during a re-encryption pass.
type ReencryptColumnReport struct {
	Column      string `json:"column"`
	Current     int    `json:"current"`
	Stale       int    `json:"stale"`
	Reencrypted int    `json:"reencrypted"`
	Unreadable  int    `json:"unreadable"`
}

// ReencryptReport summarizes a ReencryptSecrets pass across all encrypted
// columns.
type ReencryptReport struct {
	Columns     []ReencryptColumnReport `json:"columns"`
	Current     int                     `json:"current"`
	Stale       int                     `json:"stale"`
	Reencrypted int                     `json:"reencrypted"`
	Unreadable  int                     `json:"unreadable"`
}

// ReencryptSecrets walks every encrypted column (database_servers password
// columns, volume configs and notification channel configs) and re-encrypts
// values that can no longer be decrypted with the store's current cipher but
// are decryptable with one of the previous ciphers. Values already encrypted
// with the current key are left untouched; plaintext legacy values (without
// the v1: ciphertext prefix) are skipped; values no key can decrypt are left
// unchanged and counted as unreadable. When check is true nothing is written.
func (s *Store) ReencryptSecrets(previous []*cryptox.Cipher, check bool) (*ReencryptReport, error) {
	if s.cipher == nil {
		return nil, errors.New("store has no cipher configured")
	}
	report := &ReencryptReport{Columns: []ReencryptColumnReport{}}
	add := func(col ReencryptColumnReport) {
		report.Columns = append(report.Columns, col)
		report.Current += col.Current
		report.Stale += col.Stale
		report.Reencrypted += col.Reencrypted
		report.Unreadable += col.Unreadable
	}

	for _, column := range []string{"password", "ssh_password", "ssh_private_key"} {
		result, err := s.reencryptSecretColumn("database_servers", column, previous, check)
		if err != nil {
			return nil, err
		}
		result.Column = "database_servers." + column
		add(result)
	}

	volumes, err := s.reencryptConfigTable("volumes", func(t string) []string {
		return model.VolumeType(t).SensitiveFields()
	}, previous, check)
	if err != nil {
		return nil, err
	}
	volumes.Column = "volumes.config"
	add(volumes)

	channels, err := s.reencryptConfigTable("notification_channels", func(t string) []string {
		return model.NotificationChannelType(t).SensitiveFields()
	}, previous, check)
	if err != nil {
		return nil, err
	}
	channels.Column = "notification_channels.config"
	add(channels)

	return report, nil
}

type secretState int

const (
	secretPlaintext secretState = iota
	secretCurrent
	secretStale
	secretUnreadable
)

type reencryptCounts struct {
	current     int
	stale       int
	reencrypted int
	unreadable  int
}

// classifySecret determines whether value is already encrypted with the
// current key, can be re-encrypted from a previous key, or is unreadable.
func (s *Store) classifySecret(value string, previous []*cryptox.Cipher) (secretState, string, error) {
	if value == "" || !cryptox.IsEncrypted(value) {
		return secretPlaintext, value, nil
	}
	if _, err := s.cipher.Decrypt(value); err == nil {
		return secretCurrent, value, nil
	}
	for _, old := range previous {
		plain, err := old.Decrypt(value)
		if err != nil {
			continue
		}
		reencrypted, err := s.cipher.Encrypt(plain)
		if err != nil {
			return secretUnreadable, value, fmt.Errorf("encrypt secret: %w", err)
		}
		return secretStale, reencrypted, nil
	}
	return secretUnreadable, value, nil
}

func (s *Store) reencryptSecretColumn(table, column string, previous []*cryptox.Cipher, check bool) (ReencryptColumnReport, error) {
	out := ReencryptColumnReport{}
	rows, err := s.db.Query(`SELECT id FROM ` + table + ` WHERE ` + column + ` IS NOT NULL AND ` + column + ` != '' ORDER BY id`)
	if err != nil {
		return out, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return out, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()

	for _, id := range ids {
		counts, err := s.reencryptSecretRow(table, column, id, previous, check)
		if err != nil {
			return out, err
		}
		out.Current += counts.current
		out.Stale += counts.stale
		out.Reencrypted += counts.reencrypted
		out.Unreadable += counts.unreadable
	}
	return out, nil
}

func (s *Store) reencryptSecretRow(table, column, id string, previous []*cryptox.Cipher, check bool) (reencryptCounts, error) {
	var counts reencryptCounts
	if check {
		var value string
		if err := s.db.QueryRow(`SELECT `+column+` FROM `+table+` WHERE id = ?`, id).Scan(&value); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return counts, nil
			}
			return counts, err
		}
		state, _, err := s.classifySecret(value, previous)
		if err != nil {
			return counts, err
		}
		switch state {
		case secretCurrent:
			counts.current++
		case secretStale:
			counts.stale++
		case secretUnreadable:
			counts.unreadable++
		}
		return counts, nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return counts, err
	}
	defer tx.Rollback()
	var value string
	if err := tx.QueryRow(`SELECT `+column+` FROM `+table+` WHERE id = ?`, id).Scan(&value); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return counts, nil
		}
		return counts, err
	}
	state, updated, err := s.classifySecret(value, previous)
	if err != nil {
		return counts, err
	}
	switch state {
	case secretCurrent:
		counts.current++
	case secretStale:
		counts.stale++
		if _, err := tx.Exec(`UPDATE `+table+` SET `+column+` = ? WHERE id = ?`, updated, id); err != nil {
			return counts, err
		}
		counts.reencrypted++
	case secretUnreadable:
		counts.unreadable++
	}
	if err := tx.Commit(); err != nil {
		return counts, err
	}
	return counts, nil
}

func (s *Store) reencryptConfigTable(table string, sensitive func(string) []string, previous []*cryptox.Cipher, check bool) (ReencryptColumnReport, error) {
	out := ReencryptColumnReport{}
	rows, err := s.db.Query(`SELECT id FROM ` + table + ` WHERE config IS NOT NULL AND config != '' ORDER BY id`)
	if err != nil {
		return out, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return out, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return out, err
	}
	rows.Close()

	for _, id := range ids {
		counts, err := s.reencryptConfigRow(table, sensitive, id, previous, check)
		if err != nil {
			return out, err
		}
		out.Current += counts.current
		out.Stale += counts.stale
		out.Reencrypted += counts.reencrypted
		out.Unreadable += counts.unreadable
	}
	return out, nil
}

func (s *Store) reencryptConfigRow(table string, sensitive func(string) []string, id string, previous []*cryptox.Cipher, check bool) (reencryptCounts, error) {
	var counts reencryptCounts
	load := func(querier interface {
		QueryRow(query string, args ...any) *sql.Row
	}) (string, string, error) {
		var kind, rawConfig string
		err := querier.QueryRow(`SELECT type, config FROM `+table+` WHERE id = ?`, id).Scan(&kind, &rawConfig)
		return kind, rawConfig, err
	}

	classifyConfig := func(kind, rawConfig string) (map[string]any, reencryptCounts, error) {
		var local reencryptCounts
		cfg := map[string]any{}
		if err := json.Unmarshal([]byte(rawConfig), &cfg); err != nil {
			return nil, local, fmt.Errorf("decode %s config for %s: %w", table, id, err)
		}
		for _, field := range sensitive(kind) {
			value, ok := cfg[field].(string)
			if !ok || value == "" {
				continue
			}
			state, updated, err := s.classifySecret(value, previous)
			if err != nil {
				return nil, local, err
			}
			switch state {
			case secretCurrent:
				local.current++
			case secretStale:
				local.stale++
				if !check {
					cfg[field] = updated
					local.reencrypted++
				}
			case secretUnreadable:
				local.unreadable++
			}
		}
		return cfg, local, nil
	}

	if check {
		kind, rawConfig, err := load(s.db)
		if errors.Is(err, sql.ErrNoRows) {
			return counts, nil
		}
		if err != nil {
			return counts, err
		}
		_, counts, err = classifyConfig(kind, rawConfig)
		return counts, err
	}

	tx, err := s.db.Begin()
	if err != nil {
		return counts, err
	}
	defer tx.Rollback()
	kind, rawConfig, err := load(tx)
	if errors.Is(err, sql.ErrNoRows) {
		return counts, nil
	}
	if err != nil {
		return counts, err
	}
	cfg, local, err := classifyConfig(kind, rawConfig)
	if err != nil {
		return counts, err
	}
	if local.reencrypted > 0 {
		data, err := json.Marshal(cfg)
		if err != nil {
			return counts, err
		}
		if _, err := tx.Exec(`UPDATE `+table+` SET config = ? WHERE id = ?`, string(data), id); err != nil {
			return counts, err
		}
	}
	if err := tx.Commit(); err != nil {
		return counts, err
	}
	return local, nil
}
