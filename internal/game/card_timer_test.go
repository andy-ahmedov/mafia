package game

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
)

func TestRoleCardTimerAmendmentAppliesToFutureOpenings(t *testing.T) {
	for _, previouslyOpened := range []bool{false, true} {
		t.Run(fmt.Sprintf("previously_opened=%t", previouslyOpened), func(t *testing.T) {
			c := config.Default()
			d := newDriver(t, c)
			if previouslyOpened {
				d.send(Command{Kind: "name", Actor: 1, Name: "Игрок"})
				if got := d.s.DealCardDeadlineMS - d.now.UnixMilli(); got != 15_000 {
					t.Fatalf("default card duration = %d, want 15000", got)
				}
			}
			d.send(Command{Kind: "pause"})
			changed := c.Timers
			changed.RoleCardAutoHideSec = 60
			d.send(Command{Kind: "adjust_timers", Timers: &changed})
			if d.s.Config.Timers != c.Timers || d.s.DealCardVisible || d.s.DealCardDeadlineMS != 0 {
				t.Fatal("timer amendment changed the base config or reopened a private card")
			}
			d.send(Command{Kind: "resume"})
			if previouslyOpened {
				d.send(Command{Kind: "card_reveal", Actor: 1})
			} else {
				d.send(Command{Kind: "name", Actor: 1, Name: "Игрок"})
			}
			deadline := d.now.Add(time.Minute).UnixMilli()
			if d.s.DealCardDeadlineMS != deadline {
				t.Fatalf("amended card deadline = %d, want %d", d.s.DealCardDeadlineMS, deadline)
			}

			// An amendment requires pause; a rejected change cannot reschedule
			// the already opened card or mutate the accepted timer values.
			before := Clone(d.s)
			changed.RoleCardAutoHideSec = 5
			if _, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "adjust_timers", Timers: &changed}, d.now); err == nil {
				t.Fatal("running card accepted a timer amendment")
			}
			if !reflect.DeepEqual(before, d.s) {
				t.Fatal("rejected amendment changed the existing card or timers")
			}
			d.now = time.UnixMilli(deadline - 1)
			if _, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "tick", Actor: 1}, d.now); err == nil {
				t.Fatal("card expired before its amended deadline")
			}
			d.now = time.UnixMilli(deadline)
			d.send(Command{Kind: "tick", Actor: 1})
			d.send(Command{Kind: "card_reveal", Actor: 1})
			if d.s.DealCardDeadlineMS != d.now.Add(time.Minute).UnixMilli() {
				t.Fatal("reopening after expiry lost the timer amendment")
			}
			d.send(Command{Kind: "card_confirm", Actor: 1})
			d.send(Command{Kind: "name", Actor: 2, Name: "Другой игрок"})
			if d.s.DealCardDeadlineMS != d.now.Add(time.Minute).UnixMilli() {
				t.Fatal("next player's initial opening lost the timer amendment")
			}
			d.send(Command{Kind: "pause"})
			d.send(Command{Kind: "adjust_timers", Timers: &changed})
			d.send(Command{Kind: "resume"})
			d.send(Command{Kind: "card_reveal", Actor: 2})
			if d.s.DealCardDeadlineMS != d.now.Add(5*time.Second).UnixMilli() {
				t.Fatal("future opening ignored the latest timer amendment")
			}
		})
	}
}
