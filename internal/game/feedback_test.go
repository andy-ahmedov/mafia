package game

import (
	"github.com/andy-ahmedov/mafia/internal/config"
	"testing"
)

func TestChoiceFeedbackKeepsConfirmedPassAndTimeoutDistinct(t *testing.T) {
	for _, mode := range []string{"simultaneous", "sequential"} {
		t.Run(mode, func(t *testing.T) {
			c := config.Default()
			c.Start.MafiaIntroduction = false
			c.Day.SpeechesEnabled = false
			c.Day.DiscussionEnabled = false
			c.Defense.Enabled = false
			c.Voting.CandidateSource = "all_alive"
			c.Voting.InputMode = mode
			d := newDriver(t, c)
			d.deal()
			w := d.s.Current()
			d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
			actor := w.Actors[0]
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "SEAT", Seat: 2})
			// A draft, unlike a confirmed choice, must become a timeout.
			if mode == "simultaneous" {
				d.send(Command{Kind: "input", WindowID: w.ID, Actor: 2, Action: "PASS"})
				d.send(Command{Kind: "input", WindowID: w.ID, Actor: 3, Action: "SEAT", Seat: 1})
				d.send(Command{Kind: "input", WindowID: w.ID, Actor: 3, Action: "CONFIRM"})
			}
			d.finishWindow()
			result := d.s.Current()
			if result.Kind != "vote_feedback" || result.Status != "announcing" {
				t.Fatalf("missing feedback: %+v", result)
			}
			if result.Decisions[actor].Reason != "timeout_no_vote" || result.Decisions[actor].Target != 0 {
				t.Fatal("draft counted as vote")
			}
			if mode == "simultaneous" && (result.Decisions[2].Reason != "pass" || result.Decisions[3].Target != 1) {
				t.Fatal("feedback changed accepted votes")
			}
			if len(d.s.Votes) != 0 {
				t.Fatal("tally ran before feedback")
			}
			d.finishWindow()
			if mode == "sequential" && d.s.Current().Kind != "vote" {
				t.Fatal("next voter missing")
			}
		})
	}
}

func TestNominationFeedbackSurvivesPauseWithoutRepeatingNomination(t *testing.T) {
	c := config.Default()
	c.Start.MafiaIntroduction = false
	c.Day.SpeechesEnabled = false
	c.Day.DiscussionEnabled = false
	d := newDriver(t, c)
	d.deal()
	w := d.s.Current()
	if w.Kind != "nomination" {
		t.Fatal(w.Kind)
	}
	d.finishWindow()
	if d.s.Current().Kind != "nomination_feedback" {
		t.Fatal("missing nomination timeout")
	}
	old := d.s.Current().ID
	d.send(Command{Kind: "pause"})
	d.send(Command{Kind: "resume"})
	if d.s.Current().ID == old || d.s.Current().Decisions[w.Actor].Reason != "timeout_no_vote" {
		t.Fatal("feedback lost on resume")
	}
	d.finishWindow()
	if d.s.Current().Kind != "nomination" || d.s.Current().Actor == w.Actor || len(d.s.Nominations) != 0 {
		t.Fatal("nomination repeated or timeout counted")
	}
}
