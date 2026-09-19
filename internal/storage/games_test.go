package storage

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
)

func TestGameAndReceiptCommitAtomically(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "game.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, err := game.Create(config.Default(), "game-1", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateGame(ctx, state, "create-1"); err != nil {
		t.Fatal(err)
	}
	next, err := game.Apply(state, game.Command{GameID: "game-1", Kind: "name", Actor: 1, Name: "Игрок"}, time.Unix(1_000_000, 0))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("CREATE TRIGGER reject_game_update BEFORE UPDATE ON games BEGIN SELECT RAISE(FAIL,'disk failure'); END"); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitGame(ctx, state.Revision, next, "name-1"); err == nil {
		t.Fatal("commit should fail")
	}
	got, err := s.LoadGame(ctx, "game-1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Revision != state.Revision || got.Players[0].Name != "" {
		t.Fatal("failed commit changed game")
	}
	if _, found, err := s.Receipt(ctx, "game-1", "name-1"); err != nil || found {
		t.Fatalf("receipt without commit: %v %v", found, err)
	}
	if _, err := s.db.Exec("DROP TRIGGER reject_game_update"); err != nil {
		t.Fatal(err)
	}
	if err := s.CommitGame(ctx, state.Revision, next, "name-1"); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.Receipt(ctx, "game-1", "name-1"); err != nil || !found {
		t.Fatalf("missing committed receipt: %v %v", found, err)
	}
	if err := s.CommitGame(ctx, state.Revision, next, "name-2"); err != ErrConflict {
		t.Fatalf("expected CAS conflict, got %v", err)
	}
}

func TestCommittedNightDeathDoesNotRepeatAfterRestart(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "night.sqlite")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	c.PlayerCount = 5
	c.Roles = config.Roles{Civilian: 4, Mafia: 1}
	c.Start.FirstPhase = "night"
	c.Start.MafiaIntroduction = false
	state, err := game.Create(c, "night-game", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CreateGame(ctx, state, "create-night"); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	step := 0
	apply := func(cmd game.Command) {
		t.Helper()
		step++
		cmd.ID = fmt.Sprintf("step-%03d", step)
		cmd.GameID = state.GameID
		next, err := game.Apply(state, cmd, now)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.CommitGame(ctx, state.Revision, next, cmd.ID); err != nil {
			t.Fatal(err)
		}
		state = next
	}
	for seat := 1; seat <= 5; seat++ {
		apply(game.Command{Kind: "name", Actor: seat, Name: "Игрок"})
		apply(game.Command{Kind: "card_confirm", Actor: seat})
	}
	for seat := 1; seat <= 5; seat++ {
		apply(game.Command{Kind: "ready", Actor: seat})
	}
	finish := func() {
		t.Helper()
		w := state.Current()
		apply(game.Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
		now = time.UnixMilli(state.Current().DeadlineMS)
		apply(game.Command{Kind: "tick", WindowID: w.ID})
	}
	for state.Stage == "start" {
		finish()
	}
	finish() // night sleep
	w := state.Current()
	if w.Kind != "night_action" || w.Role != "mafia" {
		t.Fatalf("wrong night window: %+v", w)
	}
	apply(game.Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	actor, target := 0, 0
	for _, p := range state.Players {
		if p.Role == "mafia" {
			actor = p.Seat
		} else if target == 0 {
			target = p.Seat
		}
	}
	apply(game.Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "SEAT", Seat: target})
	apply(game.Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "CONFIRM"})
	now = time.UnixMilli(state.Current().DeadlineMS)
	apply(game.Command{Kind: "tick", WindowID: w.ID})
	finish() // role sleep commits the night resolution and morning window together
	if state.Players[target-1].Alive || len(state.Deaths) != 1 || !state.NightResolved {
		t.Fatal("night was not resolved")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	state, err = store.LoadGame(ctx, "night-game")
	if err != nil {
		t.Fatal(err)
	}
	if state.Players[target-1].Alive || len(state.Deaths) != 1 || !state.NightResolved {
		t.Fatal("committed death lost or duplicated")
	}
	finish() // public morning cannot resolve the same night again
	if len(state.Deaths) != 1 {
		t.Fatal("night death repeated after restart")
	}
}

func TestUnknownGameVersionIsNotOverwritten(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "old.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	state, err := game.Create(config.Default(), "game-1", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CreateGame(ctx, state, "create-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("UPDATE games SET snapshot=json_set(snapshot,'$.schemaVersion',999) WHERE game_id='game-1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadGame(ctx, "game-1"); err == nil {
		t.Fatal("unknown schema accepted")
	}
	if _, err := s.db.Exec("UPDATE games SET snapshot=json_set(snapshot,'$.schemaVersion',1) WHERE game_id='game-1'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadGame(ctx, "game-1"); err != nil {
		t.Fatalf("failed read replaced or damaged game: %v", err)
	}
}
