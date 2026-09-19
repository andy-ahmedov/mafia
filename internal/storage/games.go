package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/andy-ahmedov/mafia/internal/game"
)

var ErrConflict = errors.New("game revision conflict")

type Receipt struct {
	GameID    string
	CommandID string
	Revision  uint64
}

func (s *Store) Receipt(ctx context.Context, gameID, commandID string) (Receipt, bool, error) {
	var rev uint64
	err := s.db.QueryRowContext(ctx, "SELECT revision FROM command_receipts WHERE game_id=? AND command_id=?", gameID, commandID).Scan(&rev)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, err
	}
	return Receipt{gameID, commandID, rev}, true, nil
}

func (s *Store) CreationReceipt(ctx context.Context, commandID string) (Receipt, bool, error) {
	var r Receipt
	err := s.db.QueryRowContext(ctx, "SELECT game_id,revision FROM command_receipts WHERE command_id=? AND revision=1 LIMIT 1", commandID).Scan(&r.GameID, &r.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return Receipt{}, false, nil
	}
	if err != nil {
		return Receipt{}, false, err
	}
	r.CommandID = commandID
	return r, true, nil
}

func (s *Store) CreateGame(ctx context.Context, state game.State, commandID string) error {
	if err := state.Validate(); err != nil {
		return err
	}
	if commandID == "" {
		return errors.New("empty command ID")
	}
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var active string
	err = tx.QueryRowContext(ctx, "SELECT game_id FROM games WHERE status='active' LIMIT 1").Scan(&active)
	if err == nil {
		return fmt.Errorf("active game %s already exists", active)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO games(game_id,revision,status,snapshot) VALUES(?,?,?,?)", state.GameID, state.Revision, "active", data); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO command_receipts(game_id,command_id,revision) VALUES(?,?,?)", state.GameID, commandID, state.Revision); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) LoadGame(ctx context.Context, gameID string) (game.State, error) {
	var data []byte
	var revision uint64
	err := s.db.QueryRowContext(ctx, "SELECT snapshot,revision FROM games WHERE game_id=?", gameID).Scan(&data, &revision)
	if err != nil {
		return game.State{}, err
	}
	var state game.State
	if err = json.Unmarshal(data, &state); err != nil {
		return game.State{}, fmt.Errorf("invalid game snapshot: %w", err)
	}
	if err = state.Validate(); err != nil {
		return game.State{}, fmt.Errorf("invalid game snapshot: %w", err)
	}
	if state.GameID != gameID {
		return game.State{}, errors.New("snapshot game ID mismatch")
	}
	if state.Revision != revision {
		return game.State{}, errors.New("snapshot revision mismatch")
	}
	return state, nil
}

func (s *Store) ActiveGame(ctx context.Context) (game.State, bool, error) {
	var id string
	err := s.db.QueryRowContext(ctx, "SELECT game_id FROM games WHERE status='active' LIMIT 1").Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return game.State{}, false, nil
	}
	if err != nil {
		return game.State{}, false, err
	}
	state, err := s.LoadGame(ctx, id)
	return state, err == nil, err
}

func (s *Store) CommitGame(ctx context.Context, previousRevision uint64, next game.State, commandID string) error {
	if err := next.Validate(); err != nil {
		return err
	}
	if next.Revision != previousRevision+1 || commandID == "" {
		return errors.New("invalid game revision or command ID")
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var existing uint64
	err = tx.QueryRowContext(ctx, "SELECT revision FROM command_receipts WHERE game_id=? AND command_id=?", next.GameID, commandID).Scan(&existing)
	if err == nil {
		return ErrConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	status := "active"
	if next.Phase == "GAME_OVER" {
		status = "finished"
	}
	result, err := tx.ExecContext(ctx, "UPDATE games SET snapshot=?,revision=?,status=? WHERE game_id=? AND revision=?", data, next.Revision, status, next.GameID, previousRevision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO command_receipts(game_id,command_id,revision) VALUES(?,?,?)", next.GameID, commandID, next.Revision); err != nil {
		return err
	}
	return tx.Commit()
}
