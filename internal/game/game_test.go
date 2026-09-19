package game

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
)

type driver struct {
	t   *testing.T
	s   State
	now time.Time
	n   int
}

func newDriver(t *testing.T, c config.GameConfig) *driver {
	t.Helper()
	s, err := Create(c, "test-game", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	return &driver{t: t, s: s, now: time.Unix(1_000_000, 0)}
}
func (d *driver) send(c Command) {
	d.t.Helper()
	d.n++
	c.ID = fmt.Sprintf("command-%d", d.n)
	c.GameID = d.s.GameID
	next, err := Apply(d.s, c, d.now)
	if err != nil {
		d.t.Fatalf("%s phase=%s stage=%s: %v", c.Kind, d.s.Phase, d.s.Stage, err)
	}
	d.s = next
}
func (d *driver) dealReady() {
	for d.s.Phase == "DEAL" {
		seat := d.s.DealSeat
		d.send(Command{Kind: "name", Actor: seat, Name: fmt.Sprintf("Игрок %d", seat)})
		d.send(Command{Kind: "card_confirm", Actor: seat})
	}
	for seat := 1; seat <= len(d.s.Players); seat++ {
		d.send(Command{Kind: "ready", Actor: seat})
	}
}
func (d *driver) deal() {
	d.dealReady()
	for d.s.Stage == "start" {
		d.finishWindow()
	}
}
func (d *driver) finishWindow() {
	w := d.s.Current()
	if w == nil {
		d.t.Fatalf("no window in %s", d.s.Phase)
	}
	if w.Status == "announcing" {
		d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
		w = d.s.Current()
	}
	d.now = time.UnixMilli(w.DeadlineMS)
	d.send(Command{Kind: "tick", WindowID: w.ID})
}

func TestFullSyntheticGamesWithoutRealWaiting(t *testing.T) {
	for _, tc := range []struct {
		name      string
		c         config.GameConfig
		wantNight bool
	}{
		{name: "day-seven", c: func() config.GameConfig {
			c := config.Default()
			c.Start.MafiaIntroduction = false
			c.Day.SpeechesEnabled = true
			c.Day.DiscussionEnabled = true
			c.Day.VoteOnFirstDay = false
			c.MaxDays = 1
			return c
		}()},
		{name: "night-all-roles", c: func() config.GameConfig {
			c := config.Presets()["Все роли, 15"]
			c.Start.FirstPhase = "night"
			c.Start.MafiaIntroduction = true
			c.Day.VoteOnFirstDay = false
			c.MaxDays = 1
			return c
		}(), wantNight: true},
		{name: "default-with-nominations", c: func() config.GameConfig {
			c := config.Default()
			c.Start.MafiaIntroduction = false
			c.MaxDays = 2
			return c
		}(), wantNight: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDriver(t, tc.c)
			d.deal()
			seenNight := false
			for i := 0; i < 200 && d.s.Phase != "GAME_OVER"; i++ {
				if d.s.Night > 0 {
					seenNight = true
				}
				d.finishWindow()
			}
			if d.s.Phase != "GAME_OVER" || d.s.Outcome != "draw_max_days" || seenNight != tc.wantNight {
				t.Fatalf("result phase=%s outcome=%s night=%d", d.s.Phase, d.s.Outcome, d.s.Night)
			}
		})
	}
}

func TestMafiaTieUsesDonOnlyForLeader(t *testing.T) {
	c := config.Presets()["Все роли, 15"]
	s, err := Create(c, "mafia", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	mafia := []int{}
	targets := []int{}
	for _, p := range s.Players {
		if faction(p.Role) == "mafia" {
			mafia = append(mafia, p.Seat)
		} else {
			targets = append(targets, p.Seat)
		}
	}
	s.NightAlive = s.alive()
	s.NightActions = map[string]map[int]Decision{"mafia": {}}
	for i, seat := range mafia {
		target := targets[0]
		if i >= 2 {
			target = targets[1]
		}
		s.NightActions["mafia"][seat] = Decision{Target: target, Reason: "confirmed"}
	}
	don := s.roleSeat("don", false)
	s.NightActions["mafia"][don] = Decision{Target: targets[0], Reason: "confirmed"}
	// Arrange a two-two tie with the don on one of the leaders.
	others := []int{}
	for _, seat := range mafia {
		if seat != don {
			others = append(others, seat)
		}
	}
	s.NightActions["mafia"][others[0]] = Decision{Target: targets[0], Reason: "confirmed"}
	s.NightActions["mafia"][others[1]] = Decision{Target: targets[1], Reason: "confirmed"}
	s.NightActions["mafia"][others[2]] = Decision{Target: targets[1], Reason: "confirmed"}
	if target := s.mafiaTarget(); target != targets[0] {
		t.Fatalf("don tie break got %d want %d", target, targets[0])
	}
	s.Config.Mafia.Decision = "unanimous"
	if target := s.mafiaTarget(); target != 0 {
		t.Fatalf("disagreement in unanimous vote attacked %d", target)
	}
}

func TestKamikazeDelaysParityOutcome(t *testing.T) {
	c := config.Default()
	c.PlayerCount = 5
	c.Roles = config.Roles{Civilian: 2, Mafia: 2, Kamikaze: 1}
	c.Start.MafiaIntroduction = false
	s, err := Create(c, "effect", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	k := s.roleSeat("kamikaze", false)
	mafia := s.roleSeat("mafia", false)
	s.BlockSource = "day"
	s.Day = 1
	s.applyDeaths([]int{k}, "day_vote")
	if s.PendingKamikaze != k || s.outcome() != "" {
		t.Fatal("parity announced before pending ability")
	}
	s.startAftermath()
	w := s.Current()
	if w == nil || w.Kind != "kamikaze" {
		t.Fatal("missing kamikaze window")
	}
	now := time.Unix(1_000_000, 0)
	next, err := Apply(s, Command{GameID: s.GameID, Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID}, now)
	if err != nil {
		t.Fatal(err)
	}
	s = next
	next, err = Apply(s, Command{GameID: s.GameID, Kind: "input", WindowID: w.ID, Actor: k, Action: "SEAT", Seat: mafia}, now)
	if err != nil {
		t.Fatal(err)
	}
	s = next
	next, err = Apply(s, Command{GameID: s.GameID, Kind: "input", WindowID: w.ID, Actor: k, Action: "CONFIRM"}, now)
	if err != nil {
		t.Fatal(err)
	}
	s = next
	if s.Players[mafia-1].Alive || s.PendingKamikaze != 0 || s.Outcome == "mafia" || !s.KamikazeUsed {
		t.Fatalf("wrong post-effect state: %+v", s)
	}
}

func TestNightResumeKeepsPlanAndDecisions(t *testing.T) {
	c := config.Default()
	c.Start.FirstPhase = "night"
	c.Start.MafiaIntroduction = false
	d := newDriver(t, c)
	d.deal()
	d.finishWindow()
	w := d.s.Current()
	if w.Kind != "night_action" || w.Role != "mafia" {
		t.Fatalf("want mafia, got %+v", w)
	}
	d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	d.now = d.now.Add(3 * time.Second)
	d.send(Command{Kind: "pause"})
	remaining := d.s.Current().RemainingMS
	d.send(Command{Kind: "resume"})
	if d.s.Current().Kind != "night_sleep" {
		t.Fatal("resume skipped neutral sleep")
	}
	d.finishWindow()
	w = d.s.Current()
	if w.Kind != "night_action" || w.Role != "mafia" || w.RemainingMS != remaining {
		t.Fatalf("night action not restored: %+v", w)
	}
	d.finishWindow()
	if d.s.Current().Kind != "role_sleep" || d.s.Current().Role != "mafia" {
		t.Fatalf("rest of plan lost: %+v", d.s.Current())
	}
}

func TestTimerAmendmentAffectsNextNightOnly(t *testing.T) {
	c := config.Default()
	c.Start.FirstPhase = "night"
	c.Start.MafiaIntroduction = false
	c.Day.VoteOnFirstDay = false
	c.Day.DiscussionEnabled = false
	c.MaxDays = 2
	d := newDriver(t, c)
	d.deal()
	original := d.s.Current().DurationMS
	d.send(Command{Kind: "pause"})
	changed := c.Timers
	changed.SleepSec = 15
	changed.MafiaActionSec = 90
	d.send(Command{Kind: "adjust_timers", Timers: &changed})
	d.send(Command{Kind: "resume"})
	if d.s.Current().DurationMS != original || d.s.NightTimers.SleepSec != c.Timers.SleepSec {
		t.Fatal("current night timer changed")
	}
	for i := 0; i < 100 && d.s.Night < 2; i++ {
		d.finishWindow()
	}
	if d.s.Night != 2 || d.s.Current().DurationMS != ms(15) {
		t.Fatalf("future night did not use amendment: night=%d window=%+v", d.s.Night, d.s.Current())
	}
}

func TestCreateAllCountsAndRandomFailure(t *testing.T) {
	for count := 5; count <= 15; count++ {
		c := config.Default()
		c.PlayerCount = count
		c.Roles = config.Roles{Civilian: count - 1, Mafia: 1}
		s, err := Create(c, fmt.Sprintf("size-%d", count), bytes.NewReader(make([]byte, 4096)))
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Players) != count {
			t.Fatalf("count %d created %d players", count, len(s.Players))
		}
		for i, p := range s.Players {
			if p.Seat != i+1 {
				t.Fatal("duplicate or missing seat")
			}
		}
	}
	if _, err := Create(config.Default(), "failure", bytes.NewReader(nil)); err == nil {
		t.Fatal("random failure silently replaced by predictable deal")
	}
}

func TestChecksAndDoctorLimits(t *testing.T) {
	c := config.Presets()["Все роли, 15"]
	c.Detective.ResultMode = "faction"
	c.Don.HiddenFromDetective = true
	zero := 0
	c.Doctor.SelfHealLimit = &zero
	s, err := Create(c, "checks", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	detective := s.roleSeat("detective", false)
	don := s.roleSeat("don", false)
	doctor := s.roleSeat("doctor", false)
	s.NightAlive = s.alive()
	s.NightActions = map[string]map[int]Decision{"detective": {detective: {Target: don, Reason: "confirmed"}}, "don": {don: {Target: detective, Reason: "confirmed"}}}
	if s.checkResult("detective") != "city" || s.checkResult("don") != "detective" {
		t.Fatal("wrong private check result")
	}
	w := s.window("night_action", "doctor", 0, 0, 1000, []int{doctor}, s.NightAlive)
	if contains(s.choices(&w, doctor), doctor) {
		t.Fatal("zero self-heal limit permitted self-heal")
	}
	s.DoctorPrevious = don
	if contains(s.choices(&w, doctor), don) {
		t.Fatal("consecutive treatment permitted")
	}
}

func TestOneImmortalChargeCoversBothAttacks(t *testing.T) {
	c := config.Presets()["Все роли, 15"]
	one := 1
	c.Immortal.Charges = &one
	s, err := Create(c, "charges", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	immortal := s.roleSeat("immortal", false)
	mafia := s.roleSeat("mafia", false)
	maniac := s.roleSeat("maniac", false)
	s.NightAlive = s.alive()
	s.NightActions = map[string]map[int]Decision{"mafia": {mafia: {Target: immortal, Reason: "confirmed"}}, "maniac": {maniac: {Target: immortal, Reason: "confirmed"}}}
	s.resolveNight()
	if !s.Players[immortal-1].Alive || *s.ImmortalCharges != 0 || len(s.Deaths) != 0 {
		t.Fatalf("one charge did not cover two attacks: %+v", s.Deaths)
	}
}

func TestRunoffAndFinalTieThroughPhasePlanner(t *testing.T) {
	c := config.Default()
	c.Defense.Enabled = false
	c.Voting.MaxRunoffs = 1
	c.Voting.FinalTie = "no_elimination"
	c.Start.MafiaIntroduction = false
	d := newDriver(t, c)
	d.s.Day = 1
	d.s.Ballot = []int{1, 2}
	d.s.startVote(false)
	for d.s.Stage == "vote" {
		w := d.s.Current()
		if w.Kind != "vote" {
			d.finishWindow()
			continue
		}
		d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
		actor := w.Actor
		if actor == 7 {
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "CONFIRM"})
			continue
		}
		target := 1
		if actor == 1 || actor == 5 || actor == 6 {
			target = 2
		}
		d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "SEAT", Seat: target})
		d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "CONFIRM"})
	}
	if d.s.Stage != "day_result" || d.s.Round != 2 || len(d.s.Deaths) != 0 || len(d.s.Votes) != 2 {
		t.Fatalf("runoff result wrong: stage=%s round=%d deaths=%v votes=%d", d.s.Stage, d.s.Round, d.s.Deaths, len(d.s.Votes))
	}
}

func TestSimultaneousVotesSurvivePauseWithoutSharedCursor(t *testing.T) {
	c := config.Default()
	c.Defense.Enabled = false
	c.Voting.InputMode = "simultaneous"
	d := newDriver(t, c)
	d.s.Day = 1
	d.s.Ballot = []int{1, 2, 3}
	d.s.startVote(false)
	w := d.s.Current()
	if w.Kind != "vote" || len(w.Actors) != 7 {
		t.Fatalf("wrong simultaneous window: %+v", w)
	}
	d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	d.send(Command{Kind: "input", WindowID: w.ID, Actor: 1, Action: "SEAT", Seat: 2})
	d.send(Command{Kind: "input", WindowID: w.ID, Actor: 2, Action: "SEAT", Seat: 1})
	d.send(Command{Kind: "input", WindowID: w.ID, Actor: 1, Action: "CONFIRM"})
	if d.s.Current().Drafts[2] != 1 || d.s.Current().Decisions[1].Target != 2 {
		t.Fatal("one confirmation changed another cursor")
	}
	oldID := d.s.Current().ID
	d.send(Command{Kind: "pause"})
	d.send(Command{Kind: "resume"})
	w = d.s.Current()
	if w.ID == oldID || w.Decisions[1].Target != 2 || w.Drafts[2] != 1 {
		t.Fatalf("resume lost decisions or context: %+v", w)
	}
	if _, err := Apply(d.s, Command{GameID: d.s.GameID, Kind: "input", WindowID: oldID, Actor: 2, Action: "CONFIRM"}, d.now); err == nil {
		t.Fatal("stale window accepted input")
	}
	d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	d.send(Command{Kind: "input", WindowID: w.ID, Actor: 2, Action: "CONFIRM"})
	if d.s.Current().Decisions[2].Target != 1 || d.s.Current().Decisions[1].Target != 2 {
		t.Fatal("confirmed votes changed after resume")
	}
}

func TestNightWaitsFullWindowAfterAllActorsConfirm(t *testing.T) {
	c := config.Default()
	c.Start.FirstPhase = "night"
	c.Start.MafiaIntroduction = false
	d := newDriver(t, c)
	d.deal()
	d.finishWindow()
	w := d.s.Current()
	if w.Kind != "night_action" || w.Role != "mafia" {
		t.Fatalf("expected mafia window: %+v", w)
	}
	d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	target := 0
	for _, p := range d.s.Players {
		if faction(p.Role) != "mafia" {
			target = p.Seat
			break
		}
	}
	for _, actor := range w.Actors {
		d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "SEAT", Seat: target})
		d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "CONFIRM"})
	}
	if d.s.Current().ID != w.ID || len(d.s.Current().Decisions) != len(w.Actors) {
		t.Fatal("night ended early")
	}
	d.finishWindow()
	if d.s.Current().ID == w.ID {
		t.Fatal("night did not advance on deadline")
	}
}

func TestDeadConfiguredRoleKeepsNeutralNightWindowInConfiguredOrder(t *testing.T) {
	c := config.Presets()["Все роли, 15"]
	c.Night.RoleOrder = []string{"don", "maniac", "detective", "doctor", "mafia"}
	s, err := Create(c, "order", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	doctor := s.roleSeat("doctor", false)
	s.applyDeaths([]int{doctor}, "day_vote")
	s.startNight()
	roles := []string{}
	deadDoctorWindow := false
	for _, w := range s.Plan {
		if w.Kind == "night_action" {
			roles = append(roles, w.Role)
			if w.Role == "doctor" && len(w.Actors) == 0 {
				deadDoctorWindow = true
			}
		}
	}
	want := c.Night.RoleOrder
	if len(roles) != len(want) || !deadDoctorWindow {
		t.Fatalf("wrong night plan: %v dead doctor=%v", roles, deadDoctorWindow)
	}
	for i := range roles {
		if roles[i] != want[i] {
			t.Fatalf("night order %v want %v", roles, want)
		}
	}
}

func TestFirstDayWithoutVoteSkipsEmptyResultWindow(t *testing.T) {
	c := config.Default()
	c.Start.MafiaIntroduction = false
	c.Day.SpeechesEnabled = false
	c.Day.DiscussionEnabled = false
	c.Day.VoteOnFirstDay = false
	c.MaxDays = 2
	d := newDriver(t, c)
	d.deal()
	if d.s.Night != 1 || d.s.Current() == nil || d.s.Current().Kind != "night_sleep" {
		t.Fatalf("disabled first-day vote left an empty wait: phase=%s window=%+v", d.s.Phase, d.s.Current())
	}
}

func TestKamikazeImmortalPiercingSetting(t *testing.T) {
	for _, pierces := range []bool{false, true} {
		c := config.Default()
		c.PlayerCount = 5
		c.Roles = config.Roles{Civilian: 1, Mafia: 2, Kamikaze: 1, Immortal: 1}
		c.Kamikaze.PiercesImmortal = pierces
		s, err := Create(c, "piercing", bytes.NewReader(make([]byte, 4096)))
		if err != nil {
			t.Fatal(err)
		}
		k := s.roleSeat("kamikaze", false)
		target := s.roleSeat("immortal", false)
		s.Day = 1
		s.BlockSource = "day"
		s.applyDeaths([]int{k}, "day_vote")
		s.startAftermath()
		w := s.Current()
		now := time.Unix(1_000_000, 0)
		for _, cmd := range []Command{{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID}, {Kind: "input", WindowID: w.ID, Actor: k, Action: "SEAT", Seat: target}, {Kind: "input", WindowID: w.ID, Actor: k, Action: "CONFIRM"}} {
			cmd.GameID = s.GameID
			s, err = Apply(s, cmd, now)
			if err != nil {
				t.Fatal(err)
			}
		}
		if s.Players[target-1].Alive == pierces {
			t.Fatalf("pierces=%v immortal alive=%v", pierces, s.Players[target-1].Alive)
		}
	}
}

func TestVoteResolutionAndMajority(t *testing.T) {
	voters := []int{1, 2, 3, 4, 5}
	candidates := []int{1, 2}
	votes := map[int]Decision{1: {Target: 1, Reason: "confirmed"}, 2: {Target: 1, Reason: "confirmed"}, 3: {Target: 2, Reason: "confirmed"}, 4: {Target: 2, Reason: "confirmed"}, 5: {Reason: "pass"}}
	r := ResolveVote(candidates, voters, votes, "plurality", "eliminate_tied", false)
	if !r.Tie || len(r.Deaths) != 0 {
		t.Fatalf("expected runoff: %+v", r)
	}
	r = ResolveVote(candidates, voters, votes, "plurality", "eliminate_tied", true)
	if len(r.Deaths) != 2 {
		t.Fatalf("expected mass elimination: %+v", r)
	}
	r = ResolveVote(candidates, voters, votes, "absolute_majority", "eliminate_tied", true)
	if len(r.Deaths) != 0 {
		t.Fatalf("majority must prevent elimination: %+v", r)
	}
	votes[3] = Decision{Reason: "pass"}
	votes[4] = Decision{Reason: "pass"}
	r = ResolveVote(candidates, voters, votes, "absolute_majority", "no_elimination", true)
	if len(r.Deaths) != 0 {
		t.Fatalf("abstention reduced threshold: %+v", r)
	}
}

func TestNightResolutionProtectsInOrderAndChargesOnce(t *testing.T) {
	c := config.Presets()["Все роли, 15"]
	c.Doctor.Protection = "one_attack"
	c.Immortal.Scope = "mafia_only"
	one := 1
	c.Immortal.Charges = &one
	s, err := Create(c, "night", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	immortal := s.roleSeat("immortal", false)
	doctor := s.roleSeat("doctor", false)
	maniac := s.roleSeat("maniac", false)
	mafia := s.roleSeat("mafia", false)
	s.NightAlive = s.alive()
	s.NightActions = map[string]map[int]Decision{"mafia": {mafia: {Target: immortal, Reason: "confirmed"}}, "doctor": {doctor: {Target: immortal, Reason: "confirmed"}}, "maniac": {maniac: {Target: immortal, Reason: "confirmed"}}}
	s.resolveNight()
	if s.Players[immortal-1].Alive || *s.ImmortalCharges != 1 || len(s.Deaths) != 1 {
		t.Fatalf("mafia blocked first; maniac should kill unprotected immortal: %+v", s.Deaths)
	}
	s.resolveNight()
	if len(s.Deaths) != 1 {
		t.Fatal("night resolved twice")
	}
}

func TestLateInputTimesOutBeforeConfirmation(t *testing.T) {
	c := config.Default()
	c.Start.MafiaIntroduction = false
	c.Day.DiscussionEnabled = false
	c.Day.SpeechesEnabled = false
	d := newDriver(t, c)
	d.deal()
	w := d.s.Current()
	if w.Kind != "nomination" {
		t.Fatalf("unexpected %s", w.Kind)
	}
	d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
	d.now = time.UnixMilli(d.s.Current().DeadlineMS)
	d.send(Command{Kind: "input", WindowID: w.ID, Actor: w.Actor, Action: "CONFIRM"})
	if d.s.Nominations[1] != 0 || d.s.Current().ID == w.ID {
		t.Fatal("late input changed nomination")
	}
}

func TestDealCardAutoHidesAndNeedsExplicitReopen(t *testing.T) {
	d := newDriver(t, config.Default())
	d.send(Command{Kind: "name", Actor: 1, Name: "  Имя  "})
	if !d.s.DealCardVisible || d.s.Players[0].Name != "Имя" {
		t.Fatal("card or name not prepared")
	}
	d.now = time.UnixMilli(d.s.DealCardDeadlineMS)
	d.send(Command{Kind: "tick", Actor: 1})
	if d.s.DealCardVisible {
		t.Fatal("secret card remained visible")
	}
	if _, err := Apply(d.s, Command{Kind: "card_confirm", GameID: d.s.GameID, Actor: 1}, d.now); err == nil {
		t.Fatal("hidden card confirmed")
	}
	d.send(Command{Kind: "card_reveal", Actor: 1})
	d.send(Command{Kind: "card_confirm", Actor: 1})
	if d.s.DealSeat != 2 {
		t.Fatal("deal did not advance")
	}
}
