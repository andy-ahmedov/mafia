package match

import (
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestIntroductionRecoverySleepsBeforeRepeatingAnnouncement(t *testing.T) {
	for _, first := range []string{"day", "night"} {
		t.Run(first, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "intro.sqlite")
			store, err := storage.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = store.Close() }()
			m, err := New(ctx, store)
			if err != nil {
				t.Fatal(err)
			}
			c := config.Default()
			c.Start.FirstPhase = first
			c.Start.MafiaIntroduction = true
			id, err := m.Create(ctx, c, "create", bytes.NewReader(make([]byte, 4096)))
			if err != nil {
				t.Fatal(err)
			}
			now := time.Unix(1_000_000, 0)
			sequence := 0
			send := func(cmd game.Command) {
				t.Helper()
				sequence++
				cmd.ID = fmt.Sprintf("command-%d", sequence)
				cmd.GameID = id
				if _, err := m.Dispatch(ctx, cmd, now); err != nil {
					t.Fatalf("%s: %v", cmd.Kind, err)
				}
			}
			finish := func() {
				t.Helper()
				w := m.Snapshot().Current()
				send(game.Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
				now = time.UnixMilli(m.Snapshot().Current().DeadlineMS)
				send(game.Command{Kind: "tick", WindowID: w.ID})
			}
			for seat := 1; seat <= c.PlayerCount; seat++ {
				send(game.Command{Kind: "name", Actor: seat, Name: "Игрок"})
				send(game.Command{Kind: "card_confirm", Actor: seat})
			}
			for seat := 1; seat <= c.PlayerCount; seat++ {
				send(game.Command{Kind: "ready", Actor: seat})
			}
			finish() // Opening announcement and seven-second wait.
			finish() // Initial city sleep.
			intro := m.Snapshot().Current()
			if intro == nil || intro.Kind != "intro" {
				t.Fatalf("introduction not reached: %+v", intro)
			}
			send(game.Command{Kind: "cue_finished", WindowID: intro.ID, CueID: intro.CueID})
			now = now.Add(3 * time.Second)
			if err := m.Advance(ctx, now); err != nil {
				t.Fatal(err)
			}
			before := m.Snapshot()
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			store, err = storage.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			m, err = New(ctx, store)
			if err != nil {
				t.Fatal(err)
			}
			recovered := m.Snapshot()
			if recovered.Execution != "PAUSED" || recovered.Current().Kind != "intro" || recovered.Current().DeadlineMS != 0 || recovered.Current().RemainingMS != before.Current().RemainingMS {
				t.Fatalf("unsafe introduction recovery: %+v", recovered.Current())
			}
			now = now.Add(24 * time.Hour)
			send(game.Command{Kind: "resume"})
			if w := m.Snapshot().Current(); w.Kind != "night_sleep" || w.Status != "announcing" || w.RemainingMS != int64(c.Timers.SleepSec)*1000 {
				t.Fatalf("recovery skipped neutral sleep: %+v", w)
			}
			finish()
			after := m.Snapshot()
			w := after.Current()
			if w.Kind != "intro" || w.Status != "announcing" || w.RemainingMS != before.Current().RemainingMS || w.ID == intro.ID || w.CueID == intro.CueID {
				t.Fatalf("introduction not restored after recovery sleep: %+v", w)
			}
			if after.Stage != before.Stage || after.PlanIndex != before.PlanIndex || !reflect.DeepEqual(after.Plan[after.PlanIndex+1:], before.Plan[before.PlanIndex+1:]) || !reflect.DeepEqual(after.Players, before.Players) {
				t.Fatal("recovery changed the original plan or players")
			}
			finish()
			if w := m.Snapshot().Current(); w.Kind != "role_sleep" || w.Role != "mafia" {
				t.Fatalf("recovered introduction skipped mafia sleep: %+v", w)
			}
		})
	}
}
