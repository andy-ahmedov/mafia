package httpapi

import (
	"context"
	"fmt"
	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
	"github.com/andy-ahmedov/mafia/internal/storage"
	"maps"
	"path/filepath"
	"testing"
)

func TestSemanticLabDealVoteAndRecoveryProjection(t *testing.T) {
	for _, preset := range []string{"Домашняя, 5", "Все роли, 15"} {
		t.Run(preset, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			store, err := storage.Open(filepath.Join(t.TempDir(), "game.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
			r := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
			src := simulated.New()
			go r.Run(ctx, src)
			waitFor(t, func() bool { return len(r.Snapshot().Devices) == 15 })
			l, err := newLab(ctx, store, r)
			if err != nil {
				t.Fatal(err)
			}
			defer l.close()
			c := config.Presets()[preset]
			c.Start.MafiaIntroduction = false
			c.Day.DiscussionEnabled = false
			c.Defense.Enabled = false
			c.Voting.CandidateSource = "all_alive"
			c.Voting.InputMode = "simultaneous"
			if err = l.start(ctx, c, "semantic-create"); err != nil {
				t.Fatal(err)
			}
			n := 0
			send := func(seat int, action string, target int) {
				t.Helper()
				n++
				err := l.semanticInput(ctx, command{CommandID: fmt.Sprintf("semantic-%d", n), Context: l.project().Context, ConnectionID: fmt.Sprintf("sim-%02d", seat), Action: action, Target: target})
				if err != nil {
					t.Fatal(err)
				}
			}
			for seat := 1; seat <= c.PlayerCount; seat++ {
				if l.project().Players[seat-1].Role != "" {
					t.Fatal("role exposed before deal")
				}
				if err = sendLabControl(ctx, l, fmt.Sprintf("name-%d", seat), "name", fmt.Sprintf("Имя %d", seat)); err != nil {
					t.Fatal(err)
				}
				if seat == 1 {
					req := command{CommandID: "stale-confirm", Context: l.project().Context, ConnectionID: "sim-01", Action: "confirm"}
					if err = sendLabControl(ctx, l, "pause-deal", "pause", ""); err != nil {
						t.Fatal(err)
					}
					if err = sendLabControl(ctx, l, "resume-deal", "resume", ""); err != nil {
						t.Fatal(err)
					}
					send(1, "reveal", 0)
					if l.semanticInput(ctx, req) == nil {
						t.Fatal("old context accepted after pause")
					}
				}
				send(seat, "confirm", 0)
			}
			for seat := 1; seat <= c.PlayerCount; seat++ {
				send(seat, "ready", 0)
			}
			for l.state().Stage == "start" {
				w := l.state().Current()
				if err = l.finishCue(ctx, fmt.Sprintf("start-cue-%d", w.ID), w.ID, w.CueID); err != nil {
					t.Fatal(err)
				}
				if err = sendLabControl(ctx, l, fmt.Sprintf("start-tick-%d", w.ID), "skip", ""); err != nil {
					t.Fatal(err)
				}
			}
			v := l.project()
			if v.Window == nil {
				t.Fatal("missing vote")
			}
			if err = l.finishCue(ctx, "finish-vote-cue", v.Window.ID, v.Cue.ID); err != nil {
				t.Fatal(err)
			}
			send(1, "select", 2)
			send(1, "confirm", 0)
			send(2, "pass", 0)
			v = l.project()
			if v.Players[0].Decision.Target != 2 || v.Players[1].Decision.Reason != "pass" {
				t.Fatal("wrong decisions")
			}
			req := command{CommandID: "duplicate-vote", Context: v.Context, ConnectionID: "sim-03", Action: "pass"}
			if err = l.semanticInput(ctx, req); err != nil {
				t.Fatal(err)
			}
			before := l.state()
			receipt, found, err := store.Receipt(ctx, before.GameID, req.CommandID)
			if err != nil || !found {
				t.Fatalf("missing original command receipt: found=%v err=%v", found, err)
			}
			if err = l.semanticInput(ctx, req); err != nil {
				t.Fatalf("duplicate command rejected: %v", err)
			}
			after := l.state()
			replayedReceipt, found, err := store.Receipt(ctx, before.GameID, req.CommandID)
			if err != nil || !found || replayedReceipt != receipt {
				t.Fatalf("duplicate changed command receipt: before=%+v after=%+v found=%v err=%v", receipt, replayedReceipt, found, err)
			}
			// A background checkpoint may advance the global revision without
			// changing the vote. Compare the command's receipt and effects instead.
			if after.Current() == nil || after.Current().ID != before.Current().ID || !maps.Equal(after.Current().Decisions, before.Current().Decisions) {
				t.Fatal("duplicate changed vote window or decisions")
			}
			if err = sendLabControl(ctx, l, "pause-vote", "pause", ""); err != nil {
				t.Fatal(err)
			}
			v = l.project()
			if v.Window == nil || v.Window.RemainingMS <= 0 || len(v.Players[0].Controls.Actions) != 0 || v.Players[0].Decision.Target != 2 {
				t.Fatal("paused view lost decision/time")
			}
		})
	}
}

func TestCheckResultBelongsToCheckingPlayer(t *testing.T) {
	s := game.State{PlanIndex: 1, Plan: []game.Window{
		{ID: 1, Kind: "night_action", Role: "detective", Actors: []int{2}, Decisions: map[int]game.Decision{2: {Target: 3, Reason: "confirmed"}}},
		{ID: 2, Kind: "night_result", Role: "detective", Result: "mafia"},
	}}
	checker := labPlayer{Seat: 2}
	projectPlayerDecision(s, &checker)
	if checker.Result != "mafia" || checker.Decision.Target != 3 {
		t.Fatalf("missing result: %+v", checker)
	}
	other := labPlayer{Seat: 1}
	projectPlayerDecision(s, &other)
	if other.Result != "" {
		t.Fatal("check result assigned to another player")
	}
}
