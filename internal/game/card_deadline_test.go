package game

import (
	"fmt"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
)

func TestDealCardConfirmationRespectsDeadlineWithoutTick(t *testing.T) {
	for _, seat := range []int{1, config.Default().PlayerCount} {
		for _, offset := range []time.Duration{-time.Millisecond, 0, time.Second} {
			t.Run(fmt.Sprintf("seat_%d/offset_%s", seat, offset), func(t *testing.T) {
				d := newDriver(t, config.Default())
				for d.s.DealSeat < seat {
					d.send(Command{Kind: "name", Actor: d.s.DealSeat, Name: "Игрок"})
					d.send(Command{Kind: "card_confirm", Actor: d.s.DealSeat})
				}
				d.send(Command{Kind: "name", Actor: seat, Name: "  Имя  "})
				role := d.s.Players[seat-1].Role
				d.now = time.UnixMilli(d.s.DealCardDeadlineMS).Add(offset)
				// No tick is dispatched before this command.
				d.send(Command{Kind: "card_confirm", Actor: seat})
				if d.s.DealCardVisible || d.s.DealCardDeadlineMS != 0 {
					t.Fatal("card remained visible after confirmation or expiry")
				}
				if offset >= 0 {
					if d.s.DealSeat != seat || d.s.Players[seat-1].CardConfirmed || d.s.Phase != "DEAL" {
						t.Fatal("expired card advanced the deal before tick")
					}
					if _, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "card_confirm", Actor: seat}, d.now); err == nil {
						t.Fatal("hidden card confirmed without reopening")
					}
					d.send(Command{Kind: "card_reveal", Actor: seat})
					if !d.s.DealCardVisible || d.s.DealCardDeadlineMS <= d.now.UnixMilli() {
						t.Fatal("explicit reopening did not start a new card interval")
					}
					if d.s.Players[seat-1].Name != "Имя" || d.s.Players[seat-1].Role != role {
						t.Fatal("expiry or reopening changed name or role")
					}
					d.send(Command{Kind: "card_confirm", Actor: seat})
				}
				if !d.s.Players[seat-1].CardConfirmed || d.s.DealSeat != seat+1 {
					t.Fatal("timely confirmation did not advance the deal")
				}
				wantPhase := "DEAL"
				if seat == len(d.s.Players) {
					wantPhase = "READY"
				}
				if d.s.Phase != wantPhase {
					t.Fatalf("phase = %s, want %s", d.s.Phase, wantPhase)
				}
			})
		}
	}
}
