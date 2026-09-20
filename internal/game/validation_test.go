package game

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
)

// Build fixtures through public transitions so validation must keep accepting
// the same snapshots that the engine actually writes.
func validationFixture(t testing.TB, night bool) (State, time.Time) {
	t.Helper()
	c := config.Presets()["Все роли, 15"]
	c.Start.MafiaIntroduction = false
	c.Day.SpeechesEnabled = false
	c.Day.DiscussionEnabled = false
	c.Day.VoteOnFirstDay = true
	c.Voting.CandidateSource = "all_alive"
	c.Voting.InputMode = "simultaneous"
	c.Defense.Enabled = false
	if night {
		c.Start.FirstPhase = "night"
	} else {
		c.Start.FirstPhase = "day"
	}
	s, err := Create(c, "validation", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_000_000, 0)
	send := func(cmd Command) {
		t.Helper()
		cmd.GameID = s.GameID
		s, err = Apply(s, cmd, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	for s.Phase == "DEAL" {
		send(Command{Kind: "name", Actor: s.DealSeat, Name: "Игрок"})
		send(Command{Kind: "card_confirm", Actor: s.DealSeat})
	}
	for actor := 1; actor <= len(s.Players); actor++ {
		send(Command{Kind: "ready", Actor: actor})
	}
	for i := 0; i < 100; i++ {
		w := s.Current()
		if w == nil {
			t.Fatal("missing fixture window")
		}
		send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
		if w.Kind == "vote" || w.Kind == "night_action" {
			return s, now
		}
		now = time.UnixMilli(s.Current().DeadlineMS)
		send(Command{Kind: "tick", WindowID: w.ID})
	}
	t.Fatal("fixture did not reach input window")
	return State{}, now
}

func TestRejectCorruptSnapshots(t *testing.T) {
	vote, now := validationFixture(t, false)
	night, nightNow := validationFixture(t, true)
	paused, err := Apply(night, Command{GameID: night.GameID, Kind: "pause"}, nightNow)
	if err != nil {
		t.Fatal(err)
	}
	resume, err := Apply(paused, Command{GameID: night.GameID, Kind: "resume"}, nightNow)
	if err != nil {
		t.Fatal(err)
	}
	deal, err := Create(config.Default(), "deal", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		base    State
		corrupt func(*State)
	}{
		{"candidate out of range", vote, func(s *State) { s.Plan[s.PlanIndex].Candidates = []int{99} }},
		{"zero candidate", vote, func(s *State) { s.Plan[s.PlanIndex].Candidates = []int{0} }},
		{"duplicate candidates", vote, func(s *State) { s.Plan[s.PlanIndex].Candidates = []int{1, 1} }},
		{"invalid actor", vote, func(s *State) { s.Plan[s.PlanIndex].Actors = []int{99} }},
		{"duplicate actors", vote, func(s *State) { s.Plan[s.PlanIndex].Actors = []int{1, 1} }},
		{"draft from nonparticipant", night, func(s *State) {
			w := &s.Plan[s.PlanIndex]
			for _, p := range s.Players {
				if !contains(w.Actors, p.Seat) {
					w.Drafts[p.Seat] = 1
					break
				}
			}
		}},
		{"draft outside candidates", vote, func(s *State) { s.Plan[s.PlanIndex].Drafts[1] = 99 }},
		{"self vote", vote, func(s *State) { s.Config.Voting.AllowSelfVote = false; s.Plan[s.PlanIndex].Drafts[1] = 1 }},
		{"invalid decision actor", vote, func(s *State) { s.Plan[s.PlanIndex].Decisions[99] = Decision{Target: 2, Reason: "confirmed"} }},
		{"invalid decision target", vote, func(s *State) { s.Plan[s.PlanIndex].Decisions[1] = Decision{Target: 99, Reason: "confirmed"} }},
		{"confirmed zero", vote, func(s *State) { s.Plan[s.PlanIndex].Decisions[1] = Decision{Reason: "confirmed"} }},
		{"pass with target", vote, func(s *State) { s.Plan[s.PlanIndex].Decisions[1] = Decision{Target: 2, Reason: "pass"} }},
		{"unknown decision", vote, func(s *State) { s.Plan[s.PlanIndex].Decisions[1] = Decision{Reason: "unknown"} }},
		{"forbidden pass", vote, func(s *State) {
			s.Config.Voting.AllowAbstain = false
			s.Plan[s.PlanIndex].Decisions[1] = Decision{Reason: "pass"}
		}},
		{"unknown status", vote, func(s *State) { s.Plan[s.PlanIndex].Status = "unknown" }},
		{"unknown kind", vote, func(s *State) { s.Plan[s.PlanIndex].Kind = "unknown"; s.Phase = "unknown" }},
		{"phase mismatch", vote, func(s *State) { s.Phase = "NIGHT_ROLE_ACTION" }},
		{"unknown stage", vote, func(s *State) { s.Stage = "unknown" }},
		{"stage mismatch", vote, func(s *State) { s.Stage = "night" }},
		{"negative duration", vote, func(s *State) { s.Plan[s.PlanIndex].DurationMS = -1 }},
		{"negative remaining", vote, func(s *State) { s.Plan[s.PlanIndex].RemainingMS = -1 }},
		{"missing deadline", vote, func(s *State) { s.Plan[s.PlanIndex].DeadlineMS = 0 }},
		{"zero window id", vote, func(s *State) { s.Plan[s.PlanIndex].ID = 0 }},
		{"reused next id", vote, func(s *State) { s.NextWindowID = s.Current().ID }},
		{"invalid cue", vote, func(s *State) { s.Plan[s.PlanIndex].CueID = "other:1" }},
		{"negative resume index", resume, func(s *State) { s.ResumeIndex = -1 }},
		{"resume index past end", resume, func(s *State) { s.ResumeIndex = len(s.ResumePlan) }},
		{"missing resume plan", resume, func(s *State) { s.ResumePlan = nil }},
		{"invalid resume stage", resume, func(s *State) { s.ResumeStage = "resume_sleep" }},
		{"corrupt future resume window", resume, func(s *State) { s.ResumePlan[len(s.ResumePlan)-1].Actors = []int{99} }},
		{"corrupt past window", night, func(s *State) { s.Plan[0].Candidates = []int{99} }},
		{"duplicate window id", night, func(s *State) { s.Plan[0].ID = s.Current().ID; s.Plan[0].CueID = s.Current().CueID }},
		{"missing night timers", night, func(s *State) { s.NightTimers = nil }},
		{"invalid night alive", night, func(s *State) { s.NightAlive = []int{99} }},
		{"wrong night role actor", night, func(s *State) {
			w := &s.Plan[s.PlanIndex]
			for _, p := range s.Players {
				if faction(p.Role) != "mafia" {
					w.Actors = []int{p.Seat}
					break
				}
			}
		}},
		{"invalid night decision", night, func(s *State) {
			a := s.Current().Actors[0]
			s.NightActions["mafia"] = map[int]Decision{a: {Target: 99, Reason: "confirmed"}}
		}},
		{"unknown night role", night, func(s *State) { s.NightActions["unknown"] = map[int]Decision{} }},
		{"voter outside current voters", vote, func(s *State) { s.CurrentVoters = []int{2} }},
		{"forbidden candidate voter", vote, func(s *State) { s.Config.Voting.CandidatesMayVote = false }},
		{"wrong ballot in window", vote, func(s *State) { s.Plan[s.PlanIndex].Candidates = []int{2} }},
		{"false no legal target", vote, func(s *State) { s.Plan[s.PlanIndex].Decisions[1] = Decision{Reason: "no_legal_target"} }},
		{"invalid ballot", vote, func(s *State) { s.Ballot = []int{99} }},
		{"invalid voter", vote, func(s *State) { s.CurrentVoters = []int{99} }},
		{"invalid current vote", vote, func(s *State) { s.CurrentVotes[1] = Decision{Target: 99, Reason: "confirmed"} }},
		{"invalid nomination", vote, func(s *State) { s.Nominations[99] = 1 }},
		{"negative nomination", vote, func(s *State) { s.Nominations[1] = -1 }},
		{"invalid block death", vote, func(s *State) { s.BlockDeaths = []int{99} }},
		{"invalid vote history", vote, func(s *State) {
			s.Votes = []VoteRecord{{Day: 1, Round: 1, Candidates: []int{1}, Votes: map[int]Decision{2: {Target: 99, Reason: "confirmed"}}}}
		}},
		{"deal seat beyond players", deal, func(s *State) { s.DealSeat = len(s.Players) + 1 }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			bad := Clone(tc.base)
			for i := range bad.Plan {
				if bad.Plan[i].Drafts == nil {
					bad.Plan[i].Drafts = map[int]int{}
				}
				if bad.Plan[i].Decisions == nil {
					bad.Plan[i].Decisions = map[int]Decision{}
				}
			}
			if bad.NightActions == nil {
				bad.NightActions = map[string]map[int]Decision{}
			}
			if bad.Nominations == nil {
				bad.Nominations = map[int]int{}
			}
			if bad.CurrentVotes == nil {
				bad.CurrentVotes = map[int]Decision{}
			}
			tc.corrupt(&bad)
			if err := bad.Validate(); err == nil {
				t.Error("corrupt snapshot accepted")
			}
			// The command boundary must classify corruption before touching indexes.
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("Apply panicked: %v", r)
				}
			}()
			cmd := Command{GameID: bad.GameID, Kind: "input", Actor: 1, Action: "NEXT"}
			if w := bad.Current(); w != nil {
				cmd.WindowID = w.ID
				if len(w.Actors) > 0 {
					cmd.Actor = w.Actors[0]
				}
			}
			if bad.Phase == "DEAL" {
				cmd.Kind = "name"
				cmd.Actor = bad.DealSeat
				cmd.Name = "Игрок"
			}
			if _, err := Apply(bad, cmd, now); !errors.Is(err, ErrInvariant) {
				t.Errorf("want ErrInvariant, got %v", err)
			}
		})
	}
}

func FuzzValidatedSnapshotDoesNotPanic(f *testing.F) {
	for _, night := range []bool{false, true} {
		s, now := validationFixture(f, night)
		for _, kind := range []string{"", "pause", "resume"} {
			if kind != "" {
				var err error
				s, err = Apply(s, Command{GameID: s.GameID, Kind: kind}, now)
				if err != nil {
					f.Fatal(err)
				}
			}
			data, err := json.Marshal(s)
			if err != nil {
				f.Fatal(err)
			}
			f.Add(data)
		}
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var s State
		if json.Unmarshal(data, &s) != nil || s.Validate() != nil {
			return
		}
		exerciseValidatedSnapshot(s)
	})
}

func exerciseValidatedSnapshot(s State) {
	now := time.Unix(1_000_000, 0)
	commands := []Command{{Kind: "pause"}, {Kind: "resume"}, {Kind: "abort"}, {Kind: "name", Actor: s.DealSeat, Name: "Игрок"}, {Kind: "card_confirm", Actor: s.DealSeat}}
	if w := s.Current(); w != nil {
		commands = append(commands, Command{Kind: "tick", WindowID: w.ID}, Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
		for actor := 1; actor <= len(s.Players); actor++ {
			s.Controls(actor)
			for _, action := range []string{"NEXT", "PREV", "CONFIRM", "PASS"} {
				commands = append(commands, Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: action})
			}
		}
	}
	for _, cmd := range commands {
		cmd.GameID = s.GameID
		// Test both before and at the stored deadline, including nil maps and
		// unusual accepted states. A returned invariant error is safe; panic is not.
		_, _ = Apply(s, cmd, now)
		if w := s.Current(); w != nil {
			_, _ = Apply(s, cmd, time.UnixMilli(w.DeadlineMS))
		}
	}
}

// Small structured inputs keep fuzzing inside the snapshot model instead of
// spending the run deleting bytes from a large JSON document.
func FuzzSnapshotReferences(f *testing.F) {
	vote, _ := validationFixture(f, false)
	night, nightNow := validationFixture(f, true)
	paused, err := Apply(night, Command{GameID: night.GameID, Kind: "pause"}, nightNow)
	if err != nil {
		f.Fatal(err)
	}
	resume, err := Apply(paused, Command{GameID: night.GameID, Kind: "resume"}, nightNow)
	if err != nil {
		f.Fatal(err)
	}
	deal, err := Create(config.Default(), "deal", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		f.Fatal(err)
	}
	bases := []State{vote, night, resume, deal}
	for fixture := range bases {
		for field := 0; field < 24; field++ {
			f.Add(uint8(fixture), uint8(field), 1)
		}
	}
	f.Fuzz(func(t *testing.T, fixture, field uint8, value int) {
		s := Clone(bases[int(fixture)%len(bases)])
		w := s.currentMutable()
		switch field % 24 {
		case 0:
			s.DealSeat = value
		case 1:
			s.PlanIndex = value
		case 2:
			s.ResumeIndex = value
		case 3:
			s.NightAlive = []int{value}
		case 4:
			s.Ballot = []int{value}
		case 5:
			s.CurrentVoters = []int{value}
		case 6:
			s.BlockDeaths = []int{value}
		case 7:
			s.NextWindowID = uint64(value)
		case 8:
			s.PendingKamikaze = value
		case 9:
			s.CurrentVotes = map[int]Decision{value: {Target: 1, Reason: "confirmed"}}
		case 10:
			s.NightActions = map[string]map[int]Decision{"detective": {value: {Target: 1, Reason: "confirmed"}}}
		case 11:
			s.Nominations = map[int]int{value: 1}
		case 12:
			if w != nil {
				w.Candidates = []int{value}
			}
		case 13:
			if w != nil {
				w.Actors = []int{value}
			}
		case 14:
			if w != nil {
				w.Actor = value
			}
		case 15:
			if w != nil {
				w.Drafts = map[int]int{1: value}
			}
		case 16:
			if w != nil {
				w.Decisions = map[int]Decision{1: {Target: value, Reason: "confirmed"}}
			}
		case 17:
			if w != nil {
				w.RemainingMS = int64(value)
			}
		case 18:
			if w != nil {
				w.DeadlineMS = int64(value)
			}
		case 19:
			if w != nil {
				w.DurationMS = int64(value)
			}
		case 20:
			if len(s.ResumePlan) > 0 {
				s.ResumePlan[0].Candidates = []int{value}
			}
		case 21:
			s.Day = value
		case 22:
			s.Night = value
		case 23:
			s.Round = value
		}
		if s.Validate() != nil {
			return
		}
		exerciseValidatedSnapshot(s)
	})
}

func TestValidSnapshotsThroughDeathsAndRepeatedRecovery(t *testing.T) {
	c := config.Presets()["Все роли, 15"]
	c.Start.FirstPhase = "night"
	c.Start.MafiaIntroduction = true
	c.Voting.CandidateSource = "all_alive"
	c.Voting.InputMode = "simultaneous"
	c.MaxDays = 2
	c.Farewell.Enabled = true
	c.Farewell.AfterDay = true
	c.Farewell.AfterNight = true
	d := newDriver(t, c)
	d.dealReady()
	seenResume, seenPrivate, seenFarewell := false, false, false
	for steps := 0; steps < 250 && d.s.Phase != "GAME_OVER"; steps++ {
		d.send(Command{Kind: "pause"})
		data, err := json.Marshal(d.s)
		if err != nil {
			t.Fatal(err)
		}
		var restored State
		if err := json.Unmarshal(data, &restored); err != nil {
			t.Fatal(err)
		}
		if err := restored.Validate(); err != nil {
			t.Fatalf("valid recovery rejected: %v", err)
		}
		d.s = restored
		d.send(Command{Kind: "resume"})
		if d.s.Stage == "resume_sleep" {
			seenResume = true
			d.finishWindow()
		}
		w := d.s.Current()
		seenPrivate = seenPrivate || w.Kind == "night_result"
		seenFarewell = seenFarewell || w.Kind == "farewell"
		if w.Status == "announcing" {
			d.send(Command{Kind: "cue_finished", WindowID: w.ID, CueID: w.CueID})
		}
		for _, actor := range w.Actors {
			current := d.s.Current()
			if current == nil || current.ID != w.ID {
				break
			}
			targets := d.s.Controls(actor).Targets
			if len(targets) == 0 {
				continue
			}
			target := targets[0]
			if w.Kind == "vote" { // Exercise the dead actor exception for kamikaze/farewell.
				for _, candidate := range targets {
					if d.s.Players[candidate-1].Role == "kamikaze" {
						target = candidate
						break
					}
				}
			}
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "SEAT", Seat: target})
			d.send(Command{Kind: "input", WindowID: w.ID, Actor: actor, Action: "CONFIRM"})
		}
		if current := d.s.Current(); current != nil && current.ID == w.ID {
			d.finishWindow()
		}
	}
	if d.s.Phase != "GAME_OVER" || len(d.s.Deaths) == 0 || !seenResume || !seenPrivate || !seenFarewell {
		t.Fatalf("incomplete recovery coverage: phase=%s deaths=%d resume=%v private=%v farewell=%v", d.s.Phase, len(d.s.Deaths), seenResume, seenPrivate, seenFarewell)
	}
}

func TestValidationKeepsCompatibleClockAndAbortSnapshots(t *testing.T) {
	s, now := validationFixture(t, false)
	// A ticker sample captured before cue_finished can be dispatched after it.
	// Existing snapshots may contain that small excess in RemainingMS.
	s, err := Apply(s, Command{GameID: s.GameID, Kind: "checkpoint", WindowID: s.Current().ID}, now.Add(-time.Millisecond))
	if err != nil {
		t.Fatalf("queued clock sample rejected: %v", err)
	}
	if s.Current().RemainingMS <= s.Current().DurationMS {
		t.Fatal("clock fixture did not exercise compatibility")
	}
	if err := Clone(s).Validate(); err != nil {
		t.Fatalf("stored clock sample rejected: %v", err)
	}
	s, now = validationFixture(t, true)
	for _, kind := range []string{"pause", "resume", "abort"} {
		s, err = Apply(s, Command{GameID: s.GameID, Kind: kind}, now)
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
	}
	if len(s.ResumePlan) == 0 || s.Phase != "GAME_OVER" {
		t.Fatal("aborted resume fixture incomplete")
	}
	if err := Clone(s).Validate(); err != nil {
		t.Fatalf("legacy aborted resume rejected: %v", err)
	}
}
