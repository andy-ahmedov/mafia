package httpapi

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/match"
	"github.com/andy-ahmedov/mafia/internal/narration"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestRoleCardTimerAmendmentProjectionAndRecovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "card-timers.sqlite")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service, err := match.New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	id, err := service.Create(ctx, c, "create", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	voice, err := narration.Load()
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{service: service, registry: input.NewRegistry(nil, nil), voice: voice}
	sequence := 0
	send := func(cmd game.Command) time.Time {
		t.Helper()
		sequence++
		cmd.ID = fmt.Sprintf("card-timer-%d", sequence)
		cmd.GameID = id
		now := time.Now()
		if _, err := service.Dispatch(ctx, cmd, now); err != nil {
			t.Fatalf("%s: %v", cmd.Kind, err)
		}
		return now
	}
	if got := l.project().CardDurationMS; got != 15_000 {
		t.Fatalf("default projected duration = %d, want 15000", got)
	}
	send(game.Command{Kind: "pause"})
	changed := c.Timers
	changed.RoleCardAutoHideSec = 60
	send(game.Command{Kind: "adjust_timers", Timers: &changed})
	if view := l.project(); view.CardDurationMS != 60_000 || view.CardVisible {
		t.Fatalf("projection ignored accepted future card duration: %+v", view)
	}
	send(game.Command{Kind: "resume"})
	openedAt := send(game.Command{Kind: "name", Actor: 1, Name: "Игрок"})
	deadline := openedAt.Add(time.Minute).UnixMilli()
	if got := service.Snapshot().DealCardDeadlineMS; got != deadline {
		t.Fatalf("card opened with deadline %d, want %d", got, deadline)
	}
	beforeProjection := time.Now().UnixMilli()
	view := l.project()
	afterProjection := time.Now().UnixMilli()
	if !view.CardVisible || view.CardDurationMS != 60_000 || view.CardRemainingMS < deadline-afterProjection || view.CardRemainingMS > deadline-beforeProjection {
		t.Fatalf("projection disagrees with opened card interval: %+v", view)
	}
	if service.Snapshot().DealCardDeadlineMS != deadline {
		t.Fatal("projecting a card rescheduled its existing deadline")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service, err = match.New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	l.service = service
	restored := service.Snapshot()
	if restored.Config.Timers != c.Timers || restored.TimerOverrides == nil || restored.TimerOverrides.RoleCardAutoHideSec != 60 {
		t.Fatal("recovery lost the amendment or changed the base config")
	}
	if view := l.project(); view.CardVisible || view.CardRole != "" || view.CardDurationMS != 60_000 {
		t.Fatalf("recovered projection lost the duration or exposed the card: %+v", view)
	}
	send(game.Command{Kind: "resume"})
	openedAt = send(game.Command{Kind: "card_reveal", Actor: 1})
	if got := service.Snapshot().DealCardDeadlineMS; got != openedAt.Add(time.Minute).UnixMilli() {
		t.Fatal("reopening after recovery ignored the persisted amendment")
	}
	if view := l.project(); !view.CardVisible || view.CardDurationMS != 60_000 || view.CardRemainingMS <= 0 || view.CardRemainingMS > 60_000 {
		t.Fatalf("reopened projection disagrees with persisted amendment: %+v", view)
	}
}
