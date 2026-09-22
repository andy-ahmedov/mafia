package game

import (
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
)

func activateTimerWindow(d *driver) *Window {
	d.t.Helper()
	w := d.s.Current()
	if w == nil {
		d.t.Fatal("missing timer window")
	}
	if w.Status == "announcing" {
		d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	}
	return d.s.Current()
}

func amendWithoutChangingPlan(d *driver, timers config.Timers) {
	d.t.Helper()
	want := Clone(d.s)
	d.send(Command{Kind: "adjust_timers", Timers: &timers})
	want.TimerOverrides = &timers
	want.Revision++
	if !reflect.DeepEqual(d.s, want) {
		d.t.Fatal("timer amendment changed the base rules, existing plans, decisions or remaining time")
	}
}

func TestTimerAmendmentsPreserveNightAndPendingResumePlan(t *testing.T) {
	c := config.Presets()["Все роли, 15"]
	c.Start.FirstPhase, c.Start.MafiaIntroduction = "night", false
	c.Day.SpeechesEnabled, c.Day.VoteOnFirstDay = true, false
	d := newDriver(t, c)
	d.deal()
	d.finishWindow() // Initial sleep; the entire night has already been planned.
	w := activateTimerWindow(d)
	if w.Kind != "night_action" || w.Role != "mafia" {
		t.Fatalf("expected first night choice, got %+v", w)
	}
	actor := w.Actors[0]
	d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "PASS"})
	d.now = d.now.Add(3 * time.Second)
	d.send(Command{Kind: "pause"})
	remaining := d.s.Current().RemainingMS
	first := c.Timers
	first.SleepSec, first.RoleSleepSec = 11, 12
	first.MafiaActionSec, first.DoctorActionSec, first.DetectiveActionSec = 51, 52, 53
	first.ManiacActionSec, first.DonActionSec = 54, 55
	first.DetectiveResultSec, first.DonResultSec = 14, 15
	first.PublicResultSec, first.DaySpeechSec, first.DiscussionSec = 16, 65, 66
	amendWithoutChangingPlan(d, first)
	d.send(Command{Kind: "resume"})
	if d.s.Stage != "resume_sleep" || d.s.Current().DurationMS != ms(c.Timers.SleepSec) {
		t.Fatal("amendment changed the neutral sleep belonging to the current night")
	}
	activateTimerWindow(d)
	d.now = d.now.Add(time.Second)
	d.send(Command{Kind: "pause"})
	resumeRemaining := d.s.Current().RemainingMS
	second := first
	second.SleepSec, second.MafiaActionSec, second.PublicResultSec = 21, 71, 26
	second.DaySpeechSec, second.DiscussionSec = 75, 76
	amendWithoutChangingPlan(d, second)
	d.send(Command{Kind: "resume"})
	if d.s.Current().RemainingMS != resumeRemaining || d.s.Current().DurationMS != ms(c.Timers.SleepSec) {
		t.Fatal("second amendment restarted or rescheduled the pending neutral sleep")
	}
	d.finishWindow()
	w = d.s.Current()
	if w.Kind != "night_action" || w.RemainingMS != remaining || w.Decisions[actor].Reason != "pass" {
		t.Fatal("restoring the pending plan lost the accepted choice or original remaining time")
	}
	if d.s.NightTimers == nil || *d.s.NightTimers != c.Timers {
		t.Fatal("active night lost its original timer snapshot")
	}
	for steps := 0; d.s.Stage == "night" && steps < 30; steps++ {
		d.finishWindow()
	}
	if d.s.Current().Kind != "morning_result" || d.s.Current().DurationMS != ms(c.Timers.PublicResultSec) {
		t.Fatal("newly created morning result did not retain its originating night's duration")
	}
	d.finishWindow()
	if d.s.Current().Kind != "outcome" || d.s.Current().DurationMS != ms(c.Timers.PublicResultSec) {
		t.Fatal("night outcome used a newer timer amendment")
	}
	d.finishWindow()
	for _, window := range d.s.Plan {
		want := ms(second.DaySpeechSec)
		if window.Kind == "discussion" {
			want = ms(second.DiscussionSec)
		} else if window.Kind != "speech" {
			t.Fatalf("unexpected first-day window %s", window.Kind)
		}
		if window.DurationMS != want {
			t.Fatalf("new daytime %s duration = %d, want %d", window.Kind, window.DurationMS, want)
		}
	}
	for steps := 0; d.s.Night < 2 && steps < 40; steps++ {
		d.finishWindow()
	}
	if d.s.Night != 2 || d.s.NightTimers == nil || *d.s.NightTimers != second {
		t.Fatal("next night did not capture the latest amendment")
	}
	for _, window := range d.s.Plan {
		seconds := second.RoleSleepSec
		switch window.Kind {
		case "night_sleep":
			seconds = second.SleepSec
		case "night_action":
			seconds = map[string]int{"mafia": second.MafiaActionSec, "doctor": second.DoctorActionSec, "detective": second.DetectiveActionSec, "maniac": second.ManiacActionSec, "don": second.DonActionSec}[window.Role]
		case "night_result":
			seconds = map[string]int{"detective": second.DetectiveResultSec, "don": second.DonResultSec}[window.Role]
		}
		if window.DurationMS != ms(seconds) {
			t.Fatalf("next night %s/%s duration = %d, want %d", window.Kind, window.Role, window.DurationMS, ms(seconds))
		}
	}
}

func TestTimerAmendmentsApplyToNextVoteRound(t *testing.T) {
	for _, mode := range []string{"sequential", "simultaneous"} {
		t.Run(mode, func(t *testing.T) {
			c := config.Presets()["Домашняя, 5"]
			c.Start.MafiaIntroduction = false
			c.Day.DiscussionEnabled = false
			c.Day.Order = "seat_ascending"
			c.Voting.CandidateSource, c.Voting.InputMode = "all_alive", mode
			c.Voting.AllowSelfVote, c.Voting.RunoffDiscussionEnabled = true, true
			d := newDriver(t, c)
			d.deal()
			for d.s.Current().Kind != "vote" {
				d.finishWindow()
			}
			w := activateTimerWindow(d)
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: 1, Action: "SEAT", Seat: 1})
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: 1, Action: "CONFIRM"})
			activateTimerWindow(d)
			d.now = d.now.Add(2 * time.Second)
			d.send(Command{Kind: "pause"})
			remaining := d.s.Current().RemainingMS
			first := c.Timers
			first.VotePerPlayerSec, first.VoteSimultaneousSec = 41, 42
			first.RunoffDefenseSec, first.RunoffDiscussionSec, first.PublicResultSec = 43, 44, 14
			amendWithoutChangingPlan(d, first)
			d.send(Command{Kind: "resume"})
			d.send(Command{Kind: "pause"})
			second := first
			second.VotePerPlayerSec, second.VoteSimultaneousSec = 51, 52
			second.RunoffDefenseSec, second.RunoffDiscussionSec, second.PublicResultSec = 53, 54, 24
			amendWithoutChangingPlan(d, second)
			d.send(Command{Kind: "resume"})
			if d.s.Current().RemainingMS != remaining || *d.s.VoteTimers != c.Timers {
				t.Fatal("amendment changed the current round's remaining time or frozen timers")
			}
			// One vote each for seats 1 and 2, everyone else passes: a real
			// tied round must create a fresh runoff with the amended timings.
			for steps := 0; d.s.Round == 1 && steps < 20; steps++ {
				w = activateTimerWindow(d)
				if w.Kind != "vote" {
					d.finishWindow()
					continue
				}
				for _, actor := range w.Actors {
					if _, confirmed := w.Decisions[actor]; confirmed {
						continue
					}
					if actor == 2 {
						d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "SEAT", Seat: 2})
						d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "CONFIRM"})
					} else {
						d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "PASS"})
					}
				}
			}
			if d.s.Round != 2 || *d.s.VoteTimers != second || !reflect.DeepEqual(d.s.Ballot, []int{1, 2}) {
				t.Fatal("runoff lost accepted votes or did not adopt the latest amendment")
			}
			for _, window := range d.s.Plan {
				seconds := second.VotePerPlayerSec
				if window.Kind == "runoff_discussion" {
					seconds = second.RunoffDiscussionSec
				} else if window.Kind == "defense" {
					seconds = second.RunoffDefenseSec
				} else if mode == "simultaneous" {
					seconds = second.VoteSimultaneousSec
				}
				if window.DurationMS != ms(seconds) {
					t.Fatalf("runoff %s ignored the latest amendment", window.Kind)
				}
			}
			d.send(Command{Kind: "pause"})
			third := second
			third.PublicResultSec, third.SleepSec = 34, 25
			amendWithoutChangingPlan(d, third)
			d.send(Command{Kind: "resume"})
			for steps := 0; d.s.Stage == "vote" && steps < 30; steps++ {
				d.finishWindow()
			}
			if d.s.Current().Kind != "day_result" || d.s.Current().DurationMS != ms(second.PublicResultSec) {
				t.Fatal("round result did not retain its originating round's duration")
			}
			d.finishWindow()
			if d.s.Current().Kind != "outcome" || d.s.Current().DurationMS != ms(second.PublicResultSec) {
				t.Fatal("round outcome used the newer amendment")
			}
			d.finishWindow()
			if d.s.Stage != "night" || *d.s.NightTimers != third || d.s.Current().DurationMS != ms(third.SleepSec) {
				t.Fatal("new night did not use the amendment accepted during the runoff")
			}
		})
	}
}

func TestTimerAmendmentPreservesCreatedDaytimeSequence(t *testing.T) {
	c := config.Default()
	c.Start.MafiaIntroduction = false
	c.Day.SpeechesEnabled = true
	d := newDriver(t, c)
	d.deal()
	activateTimerWindow(d)
	d.now = d.now.Add(3 * time.Second)
	d.send(Command{Kind: "pause"})
	changed := c.Timers
	changed.DaySpeechSec, changed.DiscussionSec, changed.NominationSec = 95, 390, 35
	changed.DefenseSec, changed.VotePerPlayerSec = 55, 45
	amendWithoutChangingPlan(d, changed)
	d.send(Command{Kind: "resume"})
	for steps := 0; d.s.Stage == "day_pre" && steps < 40; steps++ {
		w := activateTimerWindow(d)
		want := map[string]int{"speech": c.Timers.DaySpeechSec, "discussion": c.Timers.DiscussionSec, "nomination": c.Timers.NominationSec}[w.Kind]
		if w.DurationMS != ms(want) {
			t.Fatalf("already created daytime %s changed its duration", w.Kind)
		}
		if w.Kind == "nomination" {
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: w.Actor, Action: "SEAT", Seat: 1})
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: w.Actor, Action: "CONFIRM"})
		} else {
			d.finishWindow()
		}
	}
	if d.s.Stage != "vote" || d.s.VoteTimers == nil || *d.s.VoteTimers != changed {
		t.Fatal("the next, previously uncreated vote round did not adopt the amendment")
	}
	for _, window := range d.s.Plan {
		want := changed.VotePerPlayerSec
		if window.Kind == "defense" {
			want = changed.DefenseSec
		}
		if window.DurationMS != ms(want) {
			t.Fatalf("new %s ignored the daytime amendment", window.Kind)
		}
	}
}
