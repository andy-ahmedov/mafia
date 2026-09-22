package match

import (
	"bytes"
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestExpiredCardConfirmationPersistsTimeoutAndReceipt(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "card.sqlite")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	m, err := New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.Create(ctx, config.Default(), "create", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	if _, err := m.Dispatch(ctx, game.Command{ID: "name", GameID: id, Kind: "name", Actor: 1, Name: "Имя"}, now); err != nil {
		t.Fatal(err)
	}
	role := m.Snapshot().Players[0].Role
	now = time.UnixMilli(m.Snapshot().DealCardDeadlineMS)
	late := game.Command{ID: "late-confirm", GameID: id, Kind: "card_confirm", Actor: 1}
	receipt, err := m.Dispatch(ctx, late, now)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.LoadGame(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if saved.DealCardVisible || saved.DealCardDeadlineMS != 0 || saved.DealSeat != 1 || saved.Players[0].CardConfirmed {
		t.Fatal("late confirmation did not persist an expired, unconfirmed card")
	}
	if !reflect.DeepEqual(saved, m.Snapshot()) {
		t.Fatal("published state differs from committed timeout")
	}
	if err := m.Advance(ctx, now.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved, m.Snapshot()) {
		t.Fatal("clock applied card expiry twice")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopenedStore, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopenedStore.Close() })
	m, err = New(ctx, reopenedStore)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	for _, cmd := range []game.Command{
		{ID: "resume", GameID: id, Kind: "resume"},
		{ID: "reveal", GameID: id, Kind: "card_reveal", Actor: 1},
	} {
		if _, err := m.Dispatch(ctx, cmd, now); err != nil {
			t.Fatal(err)
		}
	}
	reopened := m.Snapshot()
	if !reopened.DealCardVisible || reopened.Players[0].Name != "Имя" || reopened.Players[0].Role != role {
		t.Fatal("recovery did not preserve the current player's card")
	}
	replay, err := m.Dispatch(ctx, late, now)
	if err != nil || replay != receipt {
		t.Fatalf("duplicate receipt changed after recovery: %+v %v", replay, err)
	}
	if !reflect.DeepEqual(reopened, m.Snapshot()) {
		t.Fatal("replayed expired confirmation changed the reopened card")
	}
	if _, err := m.Dispatch(ctx, game.Command{ID: "fresh-confirm", GameID: id, Kind: "card_confirm", Actor: 1}, now); err != nil {
		t.Fatal(err)
	}
	if m.Snapshot().DealSeat != 2 || !m.Snapshot().Players[0].CardConfirmed {
		t.Fatal("fresh confirmation did not advance the deal")
	}
}
