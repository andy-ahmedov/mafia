package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	for _, q := range []string{
		"PRAGMA journal_mode=DELETE",
		"PRAGMA synchronous=FULL",
		"PRAGMA busy_timeout=5000",
		`CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY, value BLOB NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS games (game_id TEXT PRIMARY KEY, revision INTEGER NOT NULL, status TEXT NOT NULL, snapshot BLOB NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS command_receipts (game_id TEXT NOT NULL, command_id TEXT NOT NULL, revision INTEGER NOT NULL, PRIMARY KEY(game_id, command_id))`,
		`CREATE TABLE IF NOT EXISTS settings_command_receipts (command_id TEXT PRIMARY KEY)`,
	} {
		if _, err = db.Exec(q); err != nil {
			db.Close()
			return nil, fmt.Errorf("sqlite setup: %w", err)
		}
	}
	var mode string
	var sync int
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		db.Close()
		return nil, err
	}
	if err = db.QueryRow("PRAGMA synchronous").Scan(&sync); err != nil {
		db.Close()
		return nil, err
	}
	if mode != "delete" || sync != 2 {
		db.Close()
		return nil, fmt.Errorf("unsafe sqlite pragmas: %s/%d", mode, sync)
	}
	return &Store{db: db}, nil
}
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) get(ctx context.Context, key string) ([]byte, error) {
	var data []byte
	err := s.db.QueryRowContext(ctx, "SELECT value FROM settings WHERE key=?", key).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return data, err
}
func (s *Store) put(ctx context.Context, key string, data []byte) error {
	_, err := s.db.ExecContext(ctx, "INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, data)
	return err
}
func (s *Store) LoadConfig(ctx context.Context) (config.GameConfig, error) {
	data, err := s.get(ctx, "current-config")
	if err != nil {
		return config.GameConfig{}, err
	}
	if data == nil {
		return config.Default(), nil
	}
	return config.Decode(data)
}
func (s *Store) SaveConfig(ctx context.Context, c config.GameConfig) error {
	if issues := config.Validate(c); len(issues) > 0 {
		return issues
	}
	return s.put(ctx, "current-config", config.JSON(c))
}
func validName(name string) bool {
	if name != strings.TrimSpace(name) || len([]rune(name)) < 1 || len([]rune(name)) > 40 {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}
func (s *Store) SavePreset(ctx context.Context, name string, c config.GameConfig) error {
	if err := validatePreset(name, c); err != nil {
		return err
	}
	return s.put(ctx, "preset:"+name, config.JSON(c))
}
func validatePreset(name string, c config.GameConfig) error {
	if !validName(name) {
		return errors.New("имя пресета: 1…40 символов без управляющих знаков")
	}
	if _, builtin := config.Presets()[name]; builtin {
		return errors.New("встроенный пресет нельзя заменить")
	}
	if issues := config.Validate(c); len(issues) > 0 {
		return issues
	}
	return nil
}
func (s *Store) ListPresets(ctx context.Context) (map[string]config.GameConfig, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key,value FROM settings WHERE key LIKE 'preset:%' ORDER BY key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]config.GameConfig{}
	for rows.Next() {
		var key string
		var data []byte
		if err := rows.Scan(&key, &data); err != nil {
			return nil, err
		}
		c, err := config.Decode(data)
		if err != nil {
			return nil, fmt.Errorf("preset %s: %w", key, err)
		}
		result[strings.TrimPrefix(key, "preset:")] = c
	}
	return result, rows.Err()
}
func (s *Store) SaveProfile(ctx context.Context, p input.Profile) error {
	if err := p.Validate(); err != nil {
		return err
	}
	data, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return s.put(ctx, "profile:"+p.ID, data)
}
func (s *Store) ListProfiles(ctx context.Context) (map[string]input.Profile, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT key,value FROM settings WHERE key LIKE 'profile:%' ORDER BY key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[string]input.Profile{}
	for rows.Next() {
		var key string
		var data []byte
		if err := rows.Scan(&key, &data); err != nil {
			return nil, err
		}
		var p input.Profile
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, err
		}
		if err := p.Validate(); err != nil {
			return nil, fmt.Errorf("profile %s: %w", key, err)
		}
		result[p.ID] = p
	}
	return result, rows.Err()
}
