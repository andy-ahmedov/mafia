package game

import (
	"github.com/andy-ahmedov/mafia/internal/config"
	"slices"
	"testing"
)

func TestSemanticControlsAndAtomicPass(t *testing.T) {
	for _, allow := range []bool{false, true} {
		c := config.Presets()["Домашняя, 5"]
		c.Start.MafiaIntroduction = false
		c.Day.DiscussionEnabled = false
		c.Defense.Enabled = false
		c.Voting.CandidateSource = "all_alive"
		c.Voting.InputMode = "simultaneous"
		c.Voting.AllowAbstain = allow
		d := newDriver(t, c)
		d.deal()
		w := d.s.Current()
		if len(d.s.Controls(1).Actions) != 0 {
			t.Fatal("input during announcement")
		}
		d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
		w = d.s.Current()
		controls := d.s.Controls(1)
		if slices.Contains(controls.Targets, 1) || !slices.Contains(controls.Targets, 2) {
			t.Fatal("self vote permissions")
		}
		if slices.Contains(controls.Actions, "pass") != allow || slices.Contains(controls.Actions, "confirm") {
			t.Fatal("incorrect initial controls")
		}
		d.send(Command{Kind: "input", WindowID: w.ID, Actor: 1, Action: "SEAT", Seat: 2})
		if !slices.Contains(d.s.Controls(1).Actions, "confirm") {
			t.Fatal("selected vote cannot confirm")
		}
		next, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "input", WindowID: w.ID, Actor: 1, Action: "PASS"}, d.now)
		if !allow {
			if err == nil {
				t.Fatal("forbidden pass accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		d.s = next
		if got := d.s.Current().Decisions[1]; got.Reason != "pass" || got.Target != 0 {
			t.Fatalf("pass kept old target: %+v", got)
		}
		if len(d.s.Controls(1).Actions) != 0 || len(d.s.Controls(2).Actions) == 0 {
			t.Fatal("confirmation locked wrong actors")
		}
		if _, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "input", WindowID: w.ID, Actor: 1, Action: "SEAT", Seat: 3}, d.now); err == nil {
			t.Fatal("confirmed choice changed")
		}
	}
}
