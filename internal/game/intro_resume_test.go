package game

import (
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
)

func TestIntroductionResumeSleepsBeforeRepeatingAnnouncement(t *testing.T) {
	for _, first := range []string{"day", "night"} {
		for _, status := range []string{"announcing", "active"} {
			t.Run(first+"/"+status, func(t *testing.T) {
				c := config.Default()
				c.Start.FirstPhase = first
				c.Start.MafiaIntroduction = true
				c.Timers.SleepSec = 9
				d := newDriver(t, c)
				d.dealReady()
				d.finishWindow() // Opening announcement and seven-second wait.
				d.finishWindow() // Initial city sleep.
				intro := d.s.Current()
				if intro == nil || intro.Kind != "intro" {
					t.Fatalf("introduction not reached: %+v", intro)
				}
				if status == "active" {
					d.send(Command{Kind: "cue_finished", WindowID: intro.ID, CueID: intro.CueID})
					d.now = d.now.Add(3 * time.Second)
				}
				d.send(Command{Kind: "pause"})
				remaining := d.s.Current().RemainingMS
				original := Clone(d.s)
				d.now = d.now.Add(time.Hour)
				d.send(Command{Kind: "resume"})
				sleep := d.s.Current()
				if sleep == nil || sleep.Kind != "night_sleep" || sleep.Status != "announcing" || sleep.DeadlineMS != 0 || sleep.RemainingMS != ms(c.Timers.SleepSec) {
					t.Fatalf("resume skipped complete neutral sleep: %+v", sleep)
				}
				// Neither elapsed time nor the interrupted announcement can skip sleep.
				d.now = d.now.Add(time.Hour)
				for _, cmd := range []Command{
					{GameID: d.s.GameID, Kind: "tick", WindowID: sleep.ID},
					{GameID: d.s.GameID, Kind: "cue_finished", WindowID: intro.ID, CueID: intro.CueID},
				} {
					if _, err := Apply(d.s, cmd, d.now); err == nil {
						t.Fatalf("announcement barrier accepted %+v", cmd)
					}
				}
				d.send(Command{Kind: "cue_finished", WindowID: sleep.ID, CueID: sleep.CueID})
				deadline := d.s.Current().DeadlineMS
				if deadline != d.now.UnixMilli()+ms(c.Timers.SleepSec) {
					t.Fatalf("sleep countdown started before audio finished: %d", deadline)
				}
				d.now = time.UnixMilli(deadline - 1)
				if _, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "tick", WindowID: sleep.ID}, d.now); err == nil {
					t.Fatal("sleep finished before configured deadline")
				}
				d.now = time.UnixMilli(deadline)
				d.send(Command{Kind: "tick", WindowID: sleep.ID})
				restored := d.s.Current()
				if restored.Kind != "intro" || restored.Role != "mafia" || restored.Status != "announcing" || restored.DeadlineMS != 0 || restored.RemainingMS != remaining || restored.ID == intro.ID || restored.CueID == intro.CueID {
					t.Fatalf("introduction not safely restored: %+v", restored)
				}
				if d.s.Stage != original.Stage || d.s.PlanIndex != original.PlanIndex || !reflect.DeepEqual(d.s.Plan[d.s.PlanIndex+1:], original.Plan[original.PlanIndex+1:]) || !reflect.DeepEqual(d.s.Players, original.Players) {
					t.Fatal("resume changed the original plan or players")
				}
				d.send(Command{Kind: "cue_finished", WindowID: restored.ID, CueID: restored.CueID})
				if d.s.Current().DeadlineMS != d.now.UnixMilli()+remaining {
					t.Fatal("introduction did not use its saved remaining time")
				}
				d.finishWindow()
				for _, next := range original.Plan[original.PlanIndex+1:] {
					if current := d.s.Current(); current.Kind != next.Kind || current.ID != next.ID {
						t.Fatalf("remaining opening plan changed: got %+v, want %+v", current, next)
					}
					d.finishWindow()
				}
				if first == "night" && (d.s.Night != 1 || d.s.Day != 0 || d.s.Current().Kind != "night_action") {
					t.Fatalf("wrong first battle night after introduction: %+v", d.s.Current())
				}
				if first == "day" && (d.s.Day != 1 || d.s.Night != 0 || d.s.Stage != "day_pre") {
					t.Fatalf("wrong first day after introduction: day=%d night=%d stage=%s", d.s.Day, d.s.Night, d.s.Stage)
				}
			})
		}
	}
}
