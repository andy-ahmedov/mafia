package narration

import (
	"fmt"
	"strings"
	"testing"

	"github.com/andy-ahmedov/mafia/internal/game"
)

func TestEveryGameWindowHasRecordedCue(t *testing.T) {
	catalog, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := game.State{Execution: "RUNNING", Players: make([]game.Player, 15), BlockDeaths: []int{2, 7}}
	for _, kind := range []string{"intro", "speech", "discussion", "nomination", "defense", "vote", "runoff_discussion", "day_result", "night_sleep", "night_result", "role_sleep", "morning_result", "kamikaze", "farewell", "outcome"} {
		for seat := 1; seat <= 15; seat++ {
			w := game.Window{ID: 23, CueID: "game:23", Kind: kind, Status: "announcing", Actor: seat, Role: "doctor"}
			if kind == "vote" && seat == 1 {
				w.Actor = 0
			}
			s.Plan = []game.Window{w}
			cue, err := catalog.ForState(s)
			if err != nil || cue == nil || len(cue.Clips) == 0 {
				t.Fatalf("%s seat %d: cue=%+v err=%v", kind, seat, cue, err)
			}
			if cue.ID != w.CueID || cue.WindowID != w.ID {
				t.Fatalf("wrong identity for %s: %+v", kind, cue)
			}
		}
	}
	for _, role := range []string{"mafia", "doctor", "detective", "maniac", "don"} {
		for _, kind := range []string{"night_action", "role_sleep"} {
			s.Plan = []game.Window{{Kind: kind, Role: role, Status: "announcing", CueID: "role:1", ID: 1}}
			if _, err := catalog.ForState(s); err != nil {
				t.Fatalf("%s %s: %v", kind, role, err)
			}
		}
	}
	for _, outcome := range []string{"", "city", "mafia", "maniac", "draw_all_dead", "draw_max_days"} {
		s.Outcome = outcome
		s.Plan = []game.Window{{Kind: "outcome", Status: "announcing", CueID: "outcome:1", ID: 1}}
		if _, err := catalog.ForState(s); err != nil {
			t.Fatalf("outcome %q: %v", outcome, err)
		}
	}
}

func TestPrivateCheckResultIsNeverSpoken(t *testing.T) {
	catalog, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range []string{"mafia", "not_mafia", "detective", "not_detective", "maniac"} {
		s := game.State{Execution: "RUNNING", Plan: []game.Window{{ID: 4, CueID: "check:4", Kind: "night_result", Role: "detective", Status: "announcing", Result: result}}}
		cue, err := catalog.ForState(s)
		if err != nil {
			t.Fatal(err)
		}
		if len(cue.Clips) != 1 || cue.Clips[0].ID != "night_result" || strings.Contains(strings.ToLower(cue.Clips[0].Text), result) {
			t.Fatalf("private result %q in spoken cue: %+v", result, cue)
		}
	}
}

func TestNumberedDeathListUsesRecordedClips(t *testing.T) {
	catalog, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := game.State{Execution: "RUNNING", BlockDeaths: []int{2, 15}, Plan: []game.Window{{Kind: "morning_result", Status: "announcing", CueID: "morning:1", ID: 1}}}
	cue, err := catalog.ForState(s)
	if err != nil {
		t.Fatal(err)
	}
	for i, id := range []string{"morning", "eliminated_many_intro", "number_2", "number_15", "eliminated_many_end"} {
		if cue.Clips[i].ID != id {
			t.Fatalf("clip %d should be %s: %+v", i, id, cue.Clips)
		}
	}
	for i := 1; i <= 15; i++ {
		if _, err := catalog.Standalone(fmt.Sprintf("number_%d", i)); err != nil {
			t.Fatal(err)
		}
	}
}
