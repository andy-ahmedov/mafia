package match

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

type abilityRecoveryDriver struct {
	t          *testing.T
	ctx        context.Context
	path, id   string
	store      *storage.Store
	service    *Service
	now        time.Time
	sequence   int
	confirmed  []game.Command
	confirmACK []storage.Receipt
}

func newAbilityRecoveryDriver(t *testing.T, c config.GameConfig) *abilityRecoveryDriver {
	t.Helper()
	d := &abilityRecoveryDriver{t: t, ctx: context.Background(), path: filepath.Join(t.TempDir(), "abilities.sqlite"), now: time.Unix(1_000_000, 0)}
	var err error
	d.store, err = storage.Open(d.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if d.store != nil {
			_ = d.store.Close()
		}
	})
	d.service, err = New(d.ctx, d.store)
	if err != nil {
		t.Fatal(err)
	}
	d.id, err = d.service.Create(d.ctx, c, "create-abilities", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	for seat := 1; seat <= c.PlayerCount; seat++ {
		d.send(game.Command{Kind: "name", Actor: seat, Name: fmt.Sprintf("Игрок %d", seat)})
		d.send(game.Command{Kind: "card_confirm", Actor: seat})
	}
	for seat := 1; seat <= c.PlayerCount; seat++ {
		d.send(game.Command{Kind: "ready", Actor: seat})
	}
	for d.service.Snapshot().Stage == "start" {
		d.finish()
	}
	return d
}

func (d *abilityRecoveryDriver) identify(cmd game.Command) game.Command {
	d.sequence++
	cmd.GameID = d.id
	cmd.ID = fmt.Sprintf("recovery-command-%d", d.sequence)
	return cmd
}

func (d *abilityRecoveryDriver) send(cmd game.Command) storage.Receipt {
	d.t.Helper()
	if cmd.ID == "" {
		cmd = d.identify(cmd)
	}
	ack, err := d.service.Dispatch(d.ctx, cmd, d.now)
	if err != nil {
		d.t.Fatalf("%s in %s: %v", cmd.Kind, d.service.Snapshot().Phase, err)
	}
	return ack
}

func (d *abilityRecoveryDriver) active() *game.Window {
	d.t.Helper()
	w := d.service.Snapshot().Current()
	if w == nil {
		d.t.Fatal("missing action window")
	}
	if w.Status == "announcing" {
		d.send(game.Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	}
	return d.service.Snapshot().Current()
}

func (d *abilityRecoveryDriver) finish() {
	d.t.Helper()
	w := d.active()
	d.now = time.UnixMilli(w.DeadlineMS)
	d.send(game.Command{Kind: "tick", WindowID: w.ID})
}

func (d *abilityRecoveryDriver) seat(role string) int {
	d.t.Helper()
	for _, p := range d.service.Snapshot().Players {
		if p.Role == role {
			return p.Seat
		}
	}
	d.t.Fatalf("missing role %s", role)
	return 0
}

// Reach the final sleep window through real commands, with all role choices
// already committed, but leave the transaction resolving the night pending.
func (d *abilityRecoveryDriver) prepareNightResolution(targets map[string]int) game.Command {
	d.t.Helper()
	for steps := 0; steps < 30; steps++ {
		w := d.active()
		if w.Kind == "night_action" {
			for _, actor := range w.Actors {
				d.send(game.Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "SEAT", Seat: targets[w.Role]})
				cmd := d.identify(game.Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "CONFIRM"})
				d.confirmed = append(d.confirmed, cmd)
				d.confirmACK = append(d.confirmACK, d.send(cmd))
			}
		}
		s := d.service.Snapshot()
		if s.Stage == "night" && s.PlanIndex == len(s.Plan)-1 {
			if w.Kind != "role_sleep" {
				d.t.Fatalf("wrong resolution boundary: %+v", w)
			}
			d.now = time.UnixMilli(w.DeadlineMS)
			return d.identify(game.Command{Kind: "tick", WindowID: w.ID})
		}
		d.finish()
	}
	d.t.Fatal("night resolution was not reached")
	return game.Command{}
}

func (d *abilityRecoveryDriver) saved() game.State {
	d.t.Helper()
	s, err := d.store.LoadGame(d.ctx, d.id)
	if err != nil {
		d.t.Fatal(err)
	}
	return s
}

func assertAbilityEffects(t *testing.T, got, want game.State) {
	t.Helper()
	// Recovery may change only execution/announcement clocks and IDs. The
	// durable outcome of accepted choices must remain unchanged.
	got.Execution, got.Plan, got.PlanIndex, got.NextWindowID = want.Execution, want.Plan, want.PlanIndex, want.NextWindowID
	got.Revision, got.Stage, got.Phase = want.Revision, want.Stage, want.Phase
	got.ResumePlan, got.ResumeIndex, got.ResumeStage = want.ResumePlan, want.ResumeIndex, want.ResumeStage
	if !reflect.DeepEqual(got, want) {
		t.Fatal("recovery changed players, decisions, deaths, abilities, charges or outcome")
	}
}

func (d *abilityRecoveryDriver) reopen() {
	d.t.Helper()
	want := d.saved()
	if err := d.store.Close(); err != nil {
		d.t.Fatal(err)
	}
	var err error
	d.store, err = storage.Open(d.path)
	if err != nil {
		d.t.Fatal(err)
	}
	d.service, err = New(d.ctx, d.store)
	if err != nil {
		d.t.Fatal(err)
	}
	d.now = d.now.Add(24 * time.Hour)
	got := d.service.Snapshot()
	if got.Execution != "PAUSED" || got.Current() == nil || got.Current().DeadlineMS != 0 {
		d.t.Fatal("recovery did not stop the action clock")
	}
	// Before resume, even the pending plan and its accepted window decisions
	// must remain intact. Only the recovery pause and active clock are reset.
	expected := game.Clone(want)
	expected.Execution = "PAUSED"
	w := &expected.Plan[expected.PlanIndex]
	w.DeadlineMS = 0
	if w.Status == "active" {
		w.Status = "announcing"
	}
	if !reflect.DeepEqual(got, expected) {
		d.t.Fatal("recovery changed the phase, pending plan, window decisions or committed effects")
	}
	if !reflect.DeepEqual(d.saved(), want) {
		d.t.Fatal("loading recovery rewrote the last committed snapshot")
	}
	for i, cmd := range d.confirmed {
		d.assertReplay(cmd, d.confirmACK[i])
	}
}

func (d *abilityRecoveryDriver) resume() {
	d.t.Helper()
	d.send(game.Command{Kind: "resume"})
	if d.service.Snapshot().Stage == "resume_sleep" {
		d.finish()
	}
}

func (d *abilityRecoveryDriver) assertReplay(cmd game.Command, want storage.Receipt) {
	d.t.Helper()
	before, saved := d.service.Snapshot(), d.saved()
	ack := d.send(cmd)
	if ack != want || !reflect.DeepEqual(d.service.Snapshot(), before) || !reflect.DeepEqual(d.saved(), saved) {
		d.t.Fatal("replayed command changed its receipt, current state or saved effects")
	}
}

// Fail after CommitGame has updated the snapshot, while it inserts the receipt.
// SQLite must roll both writes back; this exercises the real transaction path.
func (d *abilityRecoveryDriver) rejectCommit(cmd game.Command) {
	d.t.Helper()
	before := d.saved()
	fault, err := sql.Open("sqlite", d.path)
	if err != nil {
		d.t.Fatal(err)
	}
	defer fault.Close()
	if _, err := fault.Exec(`CREATE TRIGGER reject_ability_receipt BEFORE INSERT ON command_receipts BEGIN SELECT RAISE(ABORT, 'injected ability commit failure'); END`); err != nil {
		d.t.Fatal(err)
	}
	ack, err := d.service.Dispatch(d.ctx, cmd, d.now)
	if err == nil || !strings.Contains(err.Error(), "injected ability commit failure") || ack != (storage.Receipt{}) {
		d.t.Fatalf("failed transaction claimed acceptance: receipt=%+v error=%v", ack, err)
	}
	stopped := d.service.Snapshot()
	if stopped.Execution != "SAFETY_STOP" {
		d.t.Fatal("failed transaction did not safety-stop the service")
	}
	stopped.Execution = before.Execution
	if !reflect.DeepEqual(stopped, before) || !reflect.DeepEqual(d.saved(), before) {
		d.t.Fatal("uncommitted effect escaped into memory or SQLite")
	}
	if _, found, err := d.store.Receipt(d.ctx, d.id, cmd.ID); err != nil || found {
		d.t.Fatalf("failed effect has a receipt: found=%v error=%v", found, err)
	}
	if _, err := fault.Exec(`DROP TRIGGER reject_ability_receipt`); err != nil {
		d.t.Fatal(err)
	}
}

func (d *abilityRecoveryDriver) commitAcrossRestart(cmd game.Command, boundary string) (game.Command, storage.Receipt) {
	d.t.Helper()
	before := d.service.Snapshot()
	if boundary != "after_commit" {
		if boundary == "rolled_back_commit" {
			d.rejectCommit(cmd)
		}
		d.reopen()
		if _, found, err := d.store.Receipt(d.ctx, d.id, cmd.ID); err != nil || found {
			d.t.Fatalf("uncommitted command appeared accepted after restart: %v %v", found, err)
		}
		d.resume()
		w := d.active()
		cmd.WindowID = w.ID
		if cmd.Kind == "tick" {
			d.now = time.UnixMilli(w.DeadlineMS)
		} else {
			// Drafts may be discarded on recovery. Select again, preserving the
			// command ID whose previous attempt never committed.
			d.send(game.Command{Kind: "input", WindowID: w.ID, Actor: cmd.Actor, Action: "SEAT", Seat: before.Current().Drafts[cmd.Actor]})
		}
	}
	ack := d.send(cmd)
	committed := d.service.Snapshot()
	if !reflect.DeepEqual(d.saved(), committed) {
		d.t.Fatal("accepted effect was not persisted before acknowledgement")
	}
	// Discard the service immediately after commit, before any next window or
	// announcement. The original context is intentionally stale on replay.
	d.reopen()
	d.assertReplay(cmd, ack)
	d.resume()
	d.assertReplay(cmd, ack)
	assertAbilityEffects(d.t, d.service.Snapshot(), committed)
	return cmd, ack
}

func TestKamikazeAbilityRecoveryAcrossCommit(t *testing.T) {
	for _, mafiaCount := range []int{1, 2} {
		for _, boundary := range []string{"before_commit", "rolled_back_commit", "after_commit"} {
			t.Run(fmt.Sprintf("mafia_%d/%s", mafiaCount, boundary), func(t *testing.T) {
				c := config.Default()
				c.PlayerCount = 5
				c.Roles = config.Roles{Civilian: 4 - mafiaCount, Mafia: mafiaCount, Kamikaze: 1}
				c.Start.FirstPhase, c.Start.MafiaIntroduction = "night", false
				d := newAbilityRecoveryDriver(t, c)
				kamikaze, mafia := d.seat("kamikaze"), d.seat("mafia")
				d.send(d.prepareNightResolution(map[string]int{"mafia": kamikaze}))
				d.finish() // Public morning, followed by the pending ability.
				w := d.active()
				pending := d.service.Snapshot()
				if w.Kind != "kamikaze" || pending.PendingKamikaze != kamikaze || pending.KamikazeUsed || pending.Outcome != "" || len(pending.Deaths) != 1 {
					t.Fatal("night death did not leave an unresolved kamikaze ability")
				}
				d.send(game.Command{Kind: "input", WindowID: w.ID, Actor: kamikaze, Action: "SEAT", Seat: mafia})
				cmd := d.identify(game.Command{Kind: "input", WindowID: w.ID, Actor: kamikaze, Action: "CONFIRM"})
				cmd, ack := d.commitAcrossRestart(cmd, boundary)
				got := d.service.Snapshot()
				wantOutcome := ""
				if mafiaCount == 1 {
					wantOutcome = "city"
				}
				wantDeaths := []game.Death{{Seat: kamikaze, Night: 1, Source: "night"}, {Seat: mafia, Night: 1, Source: "night_kamikaze"}}
				if got.PendingKamikaze != 0 || !got.KamikazeUsed || got.Players[kamikaze-1].Alive || got.Players[mafia-1].Alive || got.Outcome != wantOutcome || !reflect.DeepEqual(got.Deaths, wantDeaths) {
					t.Fatalf("wrong committed ability effects: pending=%d used=%v outcome=%q deaths=%+v", got.PendingKamikaze, got.KamikazeUsed, got.Outcome, got.Deaths)
				}
				if !reflect.DeepEqual(got.NightActions, pending.NightActions) || got.Current().Kind != "outcome" {
					t.Fatal("accepted night choices changed or ability was offered twice")
				}
				d.finish()
				d.assertReplay(cmd, ack)
				got = d.service.Snapshot()
				if got.PendingKamikaze != 0 || !got.KamikazeUsed || !reflect.DeepEqual(got.Deaths, wantDeaths) || got.Outcome != wantOutcome {
					t.Fatal("continuing announcements repeated the ability or changed the outcome")
				}
				if mafiaCount == 1 && got.Phase != "GAME_OVER" {
					t.Fatal("confirmed city victory was not completed")
				}
			})
		}
	}
}

func TestNightChargesRecoveryAcrossCommit(t *testing.T) {
	for _, attack := range []struct {
		name, scope string
		sameTarget  bool
	}{
		{name: "two_attacks_one_charge", scope: "all_night_attacks", sameTarget: true},
		{name: "charge_and_other_death", scope: "all_night_attacks"},
		{name: "charge_and_uncovered_attack", scope: "mafia_only", sameTarget: true},
	} {
		for _, boundary := range []string{"before_commit", "rolled_back_commit", "after_commit"} {
			t.Run(attack.name+"/"+boundary, func(t *testing.T) {
				c := config.Default()
				c.PlayerCount = 6
				c.Roles = config.Roles{Civilian: 2, Mafia: 1, Doctor: 1, Maniac: 1, Immortal: 1}
				c.Start.FirstPhase, c.Start.MafiaIntroduction = "night", false
				charges, selfHeals := 2, 2
				c.Immortal.Charges, c.Immortal.Scope = &charges, attack.scope
				c.Doctor.SelfHealLimit = &selfHeals
				d := newAbilityRecoveryDriver(t, c)
				immortal, doctor, civilian := d.seat("immortal"), d.seat("doctor"), d.seat("civilian")
				maniacTarget := civilian
				if attack.sameTarget {
					maniacTarget = immortal
				}
				cmd := d.prepareNightResolution(map[string]int{"mafia": immortal, "doctor": doctor, "maniac": maniacTarget})
				before := d.service.Snapshot()
				if before.NightResolved || *before.ImmortalCharges != 2 || before.DoctorSelfHeals != 0 || len(before.Deaths) != 0 || len(before.NightActions) != 3 {
					t.Fatal("night effects happened before its resolution transaction")
				}
				cmd, ack := d.commitAcrossRestart(cmd, boundary)
				var wantDeaths []game.Death
				if !attack.sameTarget || attack.scope == "mafia_only" {
					wantDeaths = []game.Death{{Seat: maniacTarget, Night: 1, Source: "night"}}
				}
				check := func() {
					t.Helper()
					got := d.service.Snapshot()
					if !got.NightResolved || got.ImmortalCharges == nil || *got.ImmortalCharges != 1 || got.DoctorSelfHeals != 1 || got.DoctorPrevious != doctor || got.Outcome != "" || !reflect.DeepEqual(got.Deaths, wantDeaths) || !reflect.DeepEqual(got.NightActions, before.NightActions) {
						t.Fatalf("night effects changed across recovery: resolved=%v charges=%v heals=%d previous=%d outcome=%q deaths=%+v", got.NightResolved, got.ImmortalCharges, got.DoctorSelfHeals, got.DoctorPrevious, got.Outcome, got.Deaths)
					}
					for _, player := range got.Players {
						wantAlive := len(wantDeaths) == 0 || player.Seat != wantDeaths[0].Seat
						if player.Alive != wantAlive {
							t.Fatalf("wrong persisted life state for seat %d", player.Seat)
						}
					}
				}
				check()
				if d.service.Snapshot().Current().Kind != "morning_result" {
					t.Fatal("recovery repeated a resolved night")
				}
				d.finish() // Morning may be repeated; resolution must not be.
				d.assertReplay(cmd, ack)
				check()
				d.finish() // Outcome announcement followed by the first day.
				d.assertReplay(cmd, ack)
				check()
				if d.service.Snapshot().Day != 1 {
					t.Fatal("recovered night did not continue to day one")
				}
			})
		}
	}
}
