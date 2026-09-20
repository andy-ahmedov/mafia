package match

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestCommitReceiptAndRecoveryAreStable(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "match.sqlite")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Create(ctx, config.Default(), "create-001", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	id2, err := m.Create(ctx, config.Default(), "create-001", nil)
	if err != nil || id2 != id {
		t.Fatalf("create receipt: %s %v", id2, err)
	}
	now := time.Unix(1_000_000, 0)
	cmd := game.Command{ID: "name-001", GameID: id, Kind: "name", Actor: 1, Name: "Иван"}
	r, err := m.Dispatch(ctx, cmd, now)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Actor = 2
	cmd.Name = "Подмена"
	r2, err := m.Dispatch(ctx, cmd, now)
	if err != nil || r2 != r {
		t.Fatalf("duplicate: %+v %+v %v", r, r2, err)
	}
	if m.Snapshot().Players[0].Name != "Иван" || m.Snapshot().Players[1].Name != "" {
		t.Fatal("duplicate command changed player")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m, err = New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	s := m.Snapshot()
	if s.Execution != "PAUSED" || s.DealCardVisible || s.Players[0].Role == "" || s.Players[0].Name != "Иван" {
		t.Fatalf("unsafe recovery: %+v", s)
	}
	if _, err = m.Dispatch(ctx, game.Command{ID: "resume-001", GameID: id, Kind: "resume"}, now); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Dispatch(ctx, game.Command{ID: "reveal-001", GameID: id, Kind: "card_reveal", Actor: 1}, now); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Dispatch(ctx, game.Command{ID: "confirm-001", GameID: id, Kind: "card_confirm", Actor: 1}, now); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().DealSeat != 2 {
		t.Fatal("same deal did not resume")
	}
}

func TestCheckpointRestoresRemainingTimeWithoutOfflineFastForward(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "clock.sqlite")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	c.Start.MafiaIntroduction = false
	c.Day.SpeechesEnabled = false
	c.Day.DiscussionEnabled = true
	id, err := m.Create(ctx, c, "create-001", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	for seat := 1; seat <= c.PlayerCount; seat++ {
		for _, cmd := range []game.Command{{ID: fmt.Sprintf("name-%d", seat), GameID: id, Kind: "name", Actor: seat, Name: "Игрок"}, {ID: fmt.Sprintf("card-%d", seat), GameID: id, Kind: "card_confirm", Actor: seat}} {
			if _, err := m.Dispatch(ctx, cmd, now); err != nil {
				t.Fatal(err)
			}
		}
	}
	for seat := 1; seat <= c.PlayerCount; seat++ {
		if _, err := m.Dispatch(ctx, game.Command{ID: fmt.Sprintf("ready-%d", seat), GameID: id, Kind: "ready", Actor: seat}, now); err != nil {
			t.Fatal(err)
		}
	}
	for m.Snapshot().Stage == "start" {
		w := m.Snapshot().Current()
		if _, err := m.Dispatch(ctx, game.Command{ID: fmt.Sprintf("opening-cue-%d", w.ID), GameID: id, Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID}, now); err != nil {
			t.Fatal(err)
		}
		now = time.UnixMilli(m.Snapshot().Current().DeadlineMS)
		if err := m.Advance(ctx, now); err != nil {
			t.Fatal(err)
		}
	}
	w := m.Snapshot().Current()
	if w == nil || w.Kind != "discussion" {
		t.Fatalf("wrong initial window: %+v", w)
	}
	if _, err := m.Dispatch(ctx, game.Command{ID: "cue-001", GameID: id, Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID}, now); err != nil {
		t.Fatal(err)
	}
	if err := m.Advance(ctx, now.Add(4*time.Second)); err != nil {
		t.Fatal(err)
	}
	remaining := m.Snapshot().Current().RemainingMS
	if remaining != w.DurationMS-4000 {
		t.Fatalf("bad checkpoint: %d", remaining)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m, err = New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	recovered := m.Snapshot()
	rw := recovered.Current()
	if recovered.Execution != "PAUSED" || rw.RemainingMS != remaining || rw.Status != "announcing" || rw.DeadlineMS != 0 {
		t.Fatalf("offline time changed game: %+v", rw)
	}
	later := now.Add(24 * time.Hour)
	if _, err := m.Dispatch(ctx, game.Command{ID: "resume-001", GameID: id, Kind: "resume"}, later); err != nil {
		t.Fatal(err)
	}
	rw = m.Snapshot().Current()
	if _, err := m.Dispatch(ctx, game.Command{ID: "cue-002", GameID: id, Kind: "cue_finished", WindowID: rw.ID, CueID: rw.CueID}, later); err != nil {
		t.Fatal(err)
	}
	if got := m.Snapshot().Current().DeadlineMS - later.UnixMilli(); got != remaining {
		t.Fatalf("remaining time after resume %d want %d", got, remaining)
	}
}

func TestStorageFailureStopsMemoryWithoutClaimingAcceptance(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "broken.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Create(ctx, config.Default(), "create-001", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	if _, err = m.Dispatch(ctx, game.Command{ID: "name-001", GameID: id, Kind: "name", Actor: 1, Name: "Иван"}, time.Now()); err == nil {
		t.Fatal("write/read failure reported success")
	}
	if m.Snapshot().Execution != "SAFETY_STOP" || m.Snapshot().Players[0].Name != "" {
		t.Fatal("uncommitted state was published")
	}
}

func TestNewGameAfterAbortHasNewIdentityAndCleanState(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "next.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m, err := New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	first, err := m.Create(ctx, config.Default(), "create-first", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Dispatch(ctx, game.Command{ID: "pause-first", GameID: first, Kind: "pause"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Dispatch(ctx, game.Command{ID: "abort-first", GameID: first, Kind: "abort"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	second, err := m.Create(ctx, config.Default(), "create-second", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	s := m.Snapshot()
	if second == first || s.Phase != "DEAL" || len(s.Deaths) != 0 || len(s.Votes) != 0 || s.PendingKamikaze != 0 || s.KamikazeUsed {
		t.Fatal("next game inherited prior decisions")
	}
	if _, err := m.Dispatch(ctx, game.Command{ID: "old-input", GameID: first, Kind: "name", Actor: 1, Name: "Старый"}, time.Now()); err == nil {
		t.Fatal("old game command reached new game")
	}
}

func TestInvariantFailureStopsWithoutCommitting(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "invariant.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	m, err := New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Create(ctx, config.Default(), "create", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	original := m.Snapshot()
	// Simulate a violated in-memory invariant as well as corrupted disk recovery.
	m.state.DealSeat = len(m.state.Players) + 1
	_, err = m.Dispatch(ctx, game.Command{ID: "invalid", GameID: id, Kind: "name", Actor: m.state.DealSeat, Name: "Игрок"}, time.Unix(1_000_000, 0))
	if !errors.Is(err, game.ErrInvariant) || m.Snapshot().Execution != "SAFETY_STOP" {
		t.Fatalf("want invariant safety stop, got %v", err)
	}
	saved, err := store.LoadGame(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, original) {
		t.Fatal("invalid state replaced last good snapshot")
	}
	if _, found, err := store.Receipt(ctx, id, "invalid"); err != nil || found {
		t.Fatalf("failed command acknowledged: %v %v", found, err)
	}
	if _, err := m.Dispatch(ctx, game.Command{ID: "resume", GameID: id, Kind: "resume"}, time.Now()); err == nil {
		t.Fatal("safety stopped game resumed")
	}
}
