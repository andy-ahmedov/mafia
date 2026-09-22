package storage

import (
	"context"
	"database/sql"
	"errors"

	"github.com/andy-ahmedov/mafia/internal/config"
)

// SettingsCommandApplied covers saveConfig, loadPreset and savePreset IDs for
// the lifetime of this database. Receipts contain no configuration or secrets.
func (s *Store) SettingsCommandApplied(ctx context.Context, commandID string) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM settings_command_receipts WHERE command_id=?)", commandID).Scan(&exists)
	return exists, err
}

func (s *Store) SaveConfigCommand(ctx context.Context, commandID string, c config.GameConfig) (bool, error) {
	if issues := config.Validate(c); len(issues) > 0 {
		return false, issues
	}
	return s.putSettingCommand(ctx, commandID, "current-config", config.JSON(c))
}

func (s *Store) SavePresetCommand(ctx context.Context, commandID, name string, c config.GameConfig) (bool, error) {
	if err := validatePreset(name, c); err != nil {
		return false, err
	}
	return s.putSettingCommand(ctx, commandID, "preset:"+name, config.JSON(c))
}

// The first successful command ID wins. A duplicate returns applied=false, so
// callers must not replace their current configuration with its old payload.
func (s *Store) putSettingCommand(ctx context.Context, commandID, key string, data []byte) (bool, error) {
	if commandID == "" {
		return false, errors.New("empty settings command ID")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var prior string
	err = tx.QueryRowContext(ctx, "SELECT command_id FROM settings_command_receipts WHERE command_id=?", commandID).Scan(&prior)
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, data); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO settings_command_receipts(command_id) VALUES(?)", commandID); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}
