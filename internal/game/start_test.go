package game

import (
	"github.com/andy-ahmedov/mafia/internal/config"
	"testing"
	"time"
)

func TestOpeningSequenceAndSevenSecondBarrier(t *testing.T) {
	for _, intro := range []bool{false, true} {
		for _, first := range []string{"day", "night"} {
			t.Run(first+map[bool]string{true: "-intro", false: "-no-intro"}[intro], func(t *testing.T) {
				c := config.Default()
				c.Start.MafiaIntroduction = intro
				c.Start.FirstPhase = first
				d := newDriver(t, c)
				d.dealReady()
				w := d.s.Current()
				if w.Kind != "game_start" || w.RemainingMS != 7000 || w.Status != "announcing" {
					t.Fatalf("missing start barrier: %+v", w)
				}
				d.now = d.now.Add(time.Hour)
				if _, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "tick", WindowID: w.ID}, d.now); err == nil {
					t.Fatal("clock bypassed announcement")
				}
				d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
				if d.s.Current().DeadlineMS != d.now.UnixMilli()+7000 {
					t.Fatal("pause started before speech ended")
				}
				d.send(Command{Kind: "pause"})
				remaining := d.s.Current().RemainingMS
				d.now = d.now.Add(time.Hour)
				d.send(Command{Kind: "resume"})
				if d.s.Current().RemainingMS != remaining {
					t.Fatal("pause lost opening delay")
				}
				d.finishWindow()
				if intro {
					expected := []string{"night_sleep", "intro", "role_sleep"}
					if first == "day" {
						expected = append(expected, "intro_morning")
					}
					for _, kind := range expected {
						if d.s.Current().Kind != kind {
							t.Fatalf("got %s want %s", d.s.Current().Kind, kind)
						}
						d.finishWindow()
					}
				}
				if d.s.Stage == "start" {
					t.Fatal("opening did not finish")
				}
				if intro && first == "night" && d.s.Current().Kind != "night_action" {
					t.Fatal("city should stay asleep before battle night")
				}
				if first == "night" && d.s.Night != 1 {
					t.Fatal("battle night missing")
				}
				if first == "day" && d.s.Day != 1 {
					t.Fatal("first day missing")
				}
			})
		}
	}
}
