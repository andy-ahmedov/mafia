package game

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
)

func (s *State) timers() config.Timers {
	if s.TimerOverrides != nil {
		return *s.TimerOverrides
	}
	return s.Config.Timers
}

// RoleCardDurationMS is the effective duration for a new role-card opening.
func (s State) RoleCardDurationMS() int64 {
	return ms(s.timers().RoleCardAutoHideSec)
}

func (s *State) blockTimers() config.Timers {
	if s.BlockSource == "night" && s.NightTimers != nil {
		return *s.NightTimers
	}
	if s.BlockSource == "day" && s.VoteTimers != nil {
		return *s.VoteTimers
	}
	return s.timers()
}

func (s *State) window(kind, role string, actor, round int, duration int64, actors, candidates []int) Window {
	id := s.NextWindowID
	s.NextWindowID++
	return Window{ID: id, Kind: kind, Role: role, Actor: actor, Round: round, CueID: fmt.Sprintf("%s:%d", s.GameID, id), Status: "announcing", DurationMS: duration, RemainingMS: duration, Actors: append([]int(nil), actors...), Candidates: append([]int(nil), candidates...), Drafts: map[int]int{}, Decisions: map[int]Decision{}}
}

func (s *State) setPlan(stage string, windows []Window) {
	s.Stage = stage
	s.Plan = windows
	s.PlanIndex = 0
	if len(windows) > 0 {
		s.Phase = phase(windows[0].Kind)
	}
}

func phase(kind string) string {
	switch kind {
	case "game_start":
		return "GAME_START"
	case "intro_morning":
		return "INTRO_MORNING"
	case "intro":
		return "INTRO_NIGHT"
	case "speech":
		return "DAY_SPEECHES"
	case "discussion":
		return "DAY_DISCUSSION"
	case "nomination":
		return "DAY_NOMINATIONS"
	case "defense":
		return "DAY_DEFENSE"
	case "vote":
		return "DAY_VOTE"
	case "vote_feedback":
		return "VOTE_FEEDBACK"
	case "nomination_feedback":
		return "NOMINATION_FEEDBACK"
	case "runoff_discussion":
		return "DAY_RUNOFF_DISCUSSION"
	case "day_result":
		return "DAY_RESULT"
	case "night_sleep":
		return "NIGHT_SLEEP"
	case "night_action":
		return "NIGHT_ROLE_ACTION"
	case "night_result":
		return "NIGHT_ROLE_RESULT"
	case "role_sleep":
		return "NIGHT_ROLE_SLEEP"
	case "morning_result":
		return "MORNING_RESULT"
	case "kamikaze":
		return "KAMIKAZE_ACTION"
	case "farewell":
		return "FAREWELL"
	case "outcome":
		return "OUTCOME_ANNOUNCEMENT"
	}
	return kind
}

func (s *State) startAfterReady() {
	t := s.timers()
	windows := []Window{s.window("game_start", "", 0, 0, 7000, nil, nil)}
	if s.Config.Start.MafiaIntroduction {
		windows = append(windows,
			s.window("night_sleep", "", 0, 0, ms(t.SleepSec), nil, nil),
			s.window("intro", "mafia", 0, 0, ms(t.MafiaIntroductionSec), nil, nil),
			s.window("role_sleep", "mafia", 0, 0, ms(t.RoleSleepSec), nil, nil))
		if s.Config.Start.FirstPhase == "day" {
			windows = append(windows, s.window("intro_morning", "", 0, 0, 0, nil, nil))
		}
	}
	s.setPlan("start", windows)
}
func (s *State) startFirstPhase() {
	if s.Config.Start.FirstPhase == "night" {
		s.startNight()
	} else {
		s.startDay()
	}
}

func (s *State) startDay() {
	s.Day++
	s.NightTimers = nil
	s.VoteTimers = nil
	s.Round = 0
	s.Ballot = nil
	s.Nominations = map[int]int{}
	order := ordered(s.alive(), s.Day, len(s.Players), s.Config.Day.Order == "rotate_daily")
	t := s.timers()
	windows := []Window{}
	if s.Config.Day.SpeechesEnabled {
		for _, seat := range order {
			windows = append(windows, s.window("speech", "", seat, 0, ms(t.DaySpeechSec), []int{seat}, nil))
		}
	}
	if s.Config.Day.DiscussionEnabled {
		windows = append(windows, s.window("discussion", "", 0, 0, ms(t.DiscussionSec), nil, nil))
	}
	if s.Config.Day.VoteOnFirstDay || s.Day > 1 {
		if s.Config.Voting.CandidateSource == "nominations" {
			for _, seat := range order {
				windows = append(windows, s.window("nomination", "", seat, 0, ms(t.NominationSec), []int{seat}, s.alive()))
			}
		}
	}
	s.setPlan("day_pre", windows)
	if len(windows) == 0 {
		s.afterDayPre()
	}
}

func (s *State) afterDayPre() {
	if s.Day == 1 && !s.Config.Day.VoteOnFirstDay {
		s.BlockSource = "day"
		s.BlockDeaths = nil
		s.Outcome = s.outcome()
		if s.Day >= s.Config.MaxDays && s.Outcome == "" {
			s.Outcome = "draw_max_days"
		}
		if s.Outcome != "" {
			s.startOutcome()
		} else {
			s.startNight()
		}
		return
	}
	if s.Config.Voting.CandidateSource == "all_alive" {
		s.Ballot = s.alive()
	} else {
		s.Ballot = nil
		for seat, count := range s.Nominations {
			if count >= s.Config.Voting.MinNominations {
				s.Ballot = append(s.Ballot, seat)
			}
		}
		sort.Ints(s.Ballot)
	}
	if len(s.Ballot) == 0 {
		s.dayResult(nil)
		return
	}
	s.startVote(false)
}

func (s *State) startVote(runoff bool) {
	s.Round++
	t := s.timers()
	s.VoteTimers = &t
	windows := []Window{}
	order := ordered(s.alive(), s.Day, len(s.Players), s.Config.Day.Order == "rotate_daily")
	if runoff && s.Config.Voting.RunoffDiscussionEnabled {
		windows = append(windows, s.window("runoff_discussion", "", 0, s.Round, ms(t.RunoffDiscussionSec), nil, nil))
	}
	if s.Config.Defense.Enabled && ((!runoff && s.Config.Defense.BeforeInitialVote) || (runoff && s.Config.Defense.BeforeRunoff)) {
		for _, seat := range order {
			if contains(s.Ballot, seat) {
				seconds := t.DefenseSec
				if runoff {
					seconds = t.RunoffDefenseSec
				}
				windows = append(windows, s.window("defense", "", seat, s.Round, ms(seconds), []int{seat}, nil))
			}
		}
	}
	s.CurrentVoters = nil
	s.CurrentVotes = map[int]Decision{}
	for _, seat := range order {
		if s.Config.Voting.CandidatesMayVote || !contains(s.Ballot, seat) {
			s.CurrentVoters = append(s.CurrentVoters, seat)
		}
	}
	if len(s.CurrentVoters) == 0 {
		s.dayResult(nil)
		return
	}
	activeVoters := []int{}
	for _, seat := range s.CurrentVoters {
		legal := 0
		for _, candidate := range s.Ballot {
			if s.Config.Voting.AllowSelfVote || candidate != seat {
				legal++
			}
		}
		if legal == 0 {
			s.CurrentVotes[seat] = Decision{Reason: "no_legal_target"}
		} else {
			activeVoters = append(activeVoters, seat)
		}
	}
	if len(activeVoters) == 0 {
		s.afterVote()
		return
	}
	if s.Config.Voting.InputMode == "simultaneous" {
		windows = append(windows, s.window("vote", "", 0, s.Round, ms(t.VoteSimultaneousSec), activeVoters, s.Ballot))
	} else {
		for _, seat := range activeVoters {
			windows = append(windows, s.window("vote", "", seat, s.Round, ms(t.VotePerPlayerSec), []int{seat}, s.Ballot))
		}
	}
	s.setPlan("vote", windows)
}

func (s *State) afterVote() {
	votes := map[int]Decision{}
	for k, v := range s.CurrentVotes {
		votes[k] = v
	}
	s.Votes = append(s.Votes, VoteRecord{Day: s.Day, Round: s.Round, Candidates: append([]int(nil), s.Ballot...), Votes: votes})
	final := s.Round-1 >= s.Config.Voting.MaxRunoffs
	r := ResolveVote(s.Ballot, s.CurrentVoters, votes, s.Config.Voting.Threshold, s.Config.Voting.FinalTie, final)
	if r.Tie && !final {
		s.Ballot = r.Leaders
		s.startVote(true)
		return
	}
	s.dayResult(r.Deaths)
}

func (s *State) dayResult(deaths []int) {
	s.BlockSource = "day"
	s.BlockDeaths = nil
	s.applyDeaths(deaths, "day_vote")
	s.setPlan("day_result", []Window{s.window("day_result", "", 0, 0, ms(s.blockTimers().PublicResultSec), nil, nil)})
}

func (s *State) startNight() {
	s.Night++
	s.VoteTimers = nil
	s.NightAlive = s.alive()
	s.NightActions = map[string]map[int]Decision{}
	s.NightResolved = false
	t := s.timers()
	s.NightTimers = &t
	windows := []Window{s.window("night_sleep", "", 0, 0, ms(t.SleepSec), nil, nil)}
	for _, role := range s.Config.Night.RoleOrder {
		if !s.hasNightRole(role) {
			continue
		}
		actors := []int{}
		if role == "mafia" {
			for _, seat := range s.NightAlive {
				if faction(s.Players[seat-1].Role) == "mafia" {
					actors = append(actors, seat)
				}
			}
		} else {
			seat := s.roleSeat(role, false)
			if seat != 0 && contains(s.NightAlive, seat) {
				actors = append(actors, seat)
			}
		}
		var sec int
		switch role {
		case "mafia":
			sec = t.MafiaActionSec
		case "doctor":
			sec = t.DoctorActionSec
		case "detective":
			sec = t.DetectiveActionSec
		case "maniac":
			sec = t.ManiacActionSec
		case "don":
			sec = t.DonActionSec
		}
		windows = append(windows, s.window("night_action", role, 0, 0, ms(sec), actors, s.NightAlive))
		if role == "detective" || role == "don" {
			resultSec := t.DetectiveResultSec
			if role == "don" {
				resultSec = t.DonResultSec
			}
			windows = append(windows, s.window("night_result", role, 0, 0, ms(resultSec), nil, nil))
		}
		windows = append(windows, s.window("role_sleep", role, 0, 0, ms(t.RoleSleepSec), nil, nil))
	}
	s.setPlan("night", windows)
}
func (s State) hasNightRole(role string) bool {
	switch role {
	case "mafia":
		return s.Config.Roles.Mafia+s.Config.Roles.Don > 0
	case "doctor":
		return s.Config.Roles.Doctor > 0
	case "detective":
		return s.Config.Roles.Detective > 0
	case "maniac":
		return s.Config.Roles.Maniac > 0
	case "don":
		return s.Config.Roles.Don > 0 && s.Config.Don.CheckEnabled
	}
	return false
}

func (s *State) startAftermath() {
	if s.PendingKamikaze != 0 {
		if len(s.alive()) == 0 {
			s.KamikazeUsed = true
			s.PendingKamikaze = 0
			s.startAftermath()
			return
		}
		actor := s.PendingKamikaze
		s.setPlan("kamikaze", []Window{s.window("kamikaze", "", actor, 0, ms(s.blockTimers().KamikazeActionSec), []int{actor}, s.alive())})
		return
	}
	s.Outcome = s.outcome()
	if s.BlockSource == "day" && s.Day >= s.Config.MaxDays && s.Outcome == "" {
		s.Outcome = "draw_max_days"
	}
	if s.Config.Farewell.Enabled && ((s.BlockSource == "day" && s.Config.Farewell.AfterDay) || (s.BlockSource == "night" && s.Config.Farewell.AfterNight)) {
		seats := append([]int(nil), s.BlockDeaths...)
		sort.Ints(seats)
		windows := []Window{}
		for _, seat := range seats {
			windows = append(windows, s.window("farewell", "", seat, 0, ms(s.blockTimers().FarewellSec), []int{seat}, nil))
		}
		if len(windows) > 0 {
			s.setPlan("farewell", windows)
			return
		}
	}
	s.startOutcome()
}
func (s *State) startOutcome() {
	s.setPlan("outcome", []Window{s.window("outcome", "", 0, 0, ms(s.blockTimers().PublicResultSec), nil, nil)})
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

func (s *State) choices(w *Window, actor int) []int {
	if !contains(w.Actors, actor) {
		return nil
	}
	out := []int{}
	for _, seat := range w.Candidates {
		if !s.Players[seat-1].Alive && w.Kind != "night_action" {
			continue
		}
		if w.Kind == "nomination" && !s.Config.Voting.AllowSelfNomination && seat == actor {
			continue
		}
		if w.Kind == "vote" && !s.Config.Voting.AllowSelfVote && seat == actor {
			continue
		}
		if w.Kind == "night_action" {
			if w.Role == "mafia" && faction(s.Players[seat-1].Role) == "mafia" {
				continue
			}
			if w.Role != "mafia" && seat == actor && w.Role != "doctor" {
				continue
			}
			if w.Role == "doctor" && seat == actor && s.Config.Doctor.SelfHealLimit != nil && s.DoctorSelfHeals >= *s.Config.Doctor.SelfHealLimit {
				continue
			}
			if w.Role == "doctor" && !s.Config.Doctor.AllowConsecutiveTarget && seat == s.DoctorPrevious {
				continue
			}
		}
		out = append(out, seat)
	}
	return out
}
func (s State) passAllowed(w *Window) bool {
	switch w.Kind {
	case "nomination", "kamikaze":
		return true
	case "vote":
		return s.Config.Voting.AllowAbstain
	case "night_action":
		return s.Config.Night.AllowPass
	}
	return false
}

func (s *State) finishCurrent(now time.Time) error {
	w := &s.Plan[s.PlanIndex]
	if w.Decisions == nil {
		w.Decisions = map[int]Decision{}
	}
	if s.Nominations == nil {
		s.Nominations = map[int]int{}
	}
	if s.CurrentVotes == nil {
		s.CurrentVotes = map[int]Decision{}
	}
	if s.NightActions == nil {
		s.NightActions = map[string]map[int]Decision{}
	}
	if w.Kind == "nomination" || w.Kind == "vote" || w.Kind == "night_action" || w.Kind == "kamikaze" {
		for _, actor := range w.Actors {
			if _, ok := w.Decisions[actor]; !ok {
				reason := "timeout_no_vote"
				if len(s.choices(w, actor)) == 0 {
					reason = "no_legal_target"
				}
				w.Decisions[actor] = Decision{Reason: reason}
			}
		}
	}
	switch w.Kind {
	case "nomination":
		for _, d := range w.Decisions {
			if d.Reason == "confirmed" {
				s.Nominations[d.Target]++
			}
		}
	case "vote":
		for actor, d := range w.Decisions {
			s.CurrentVotes[actor] = d
		}
	case "night_action":
		s.NightActions[w.Role] = map[int]Decision{}
		for actor, d := range w.Decisions {
			s.NightActions[w.Role][actor] = d
		}
		if (w.Role == "detective" || w.Role == "don") && s.PlanIndex+1 < len(s.Plan) {
			s.Plan[s.PlanIndex+1].Result = s.checkResult(w.Role)
		}
	case "kamikaze":
		if !s.KamikazeUsed {
			d := w.Decisions[s.PendingKamikaze]
			if d.Reason == "confirmed" && d.Target > 0 && (s.Config.Kamikaze.PiercesImmortal || s.Players[d.Target-1].Role != "immortal") {
				s.applyDeaths([]int{d.Target}, s.BlockSource+"_kamikaze")
			}
			s.KamikazeUsed = true
			s.PendingKamikaze = 0
		}
	}
	// Announce uncounted choices before advancing or tallying. This is a
	// durable, input-free window; accepted votes and the tally rules stay intact.
	if w.Kind == "vote" || w.Kind == "nomination" {
		missing := false
		for _, d := range w.Decisions {
			missing = missing || d.Reason != "confirmed"
		}
		if missing {
			feedback := s.window(w.Kind+"_feedback", "", w.Actor, w.Round, 0, nil, nil)
			for actor, d := range w.Decisions {
				feedback.Decisions[actor] = d
			}
			tail := append([]Window(nil), s.Plan[s.PlanIndex+1:]...)
			s.Plan = append(s.Plan[:s.PlanIndex+1], feedback)
			s.Plan = append(s.Plan, tail...)
		}
	}
	s.PlanIndex++
	if s.PlanIndex < len(s.Plan) {
		s.Phase = phase(s.Plan[s.PlanIndex].Kind)
		return nil
	}
	switch s.Stage {
	case "start", "intro":
		familiarNight := s.Stage == "start" && s.Config.Start.MafiaIntroduction && s.Config.Start.FirstPhase == "night"
		s.startFirstPhase()
		if familiarNight {
			// The introduction already put the city to sleep and closed the
			// mafia's eyes. Continue with the first battle-night role.
			s.PlanIndex = 1
			s.Phase = phase(s.Plan[s.PlanIndex].Kind)
		}
	case "day_pre":
		s.afterDayPre()
	case "vote":
		s.afterVote()
	case "day_result", "morning_result", "kamikaze":
		s.startAftermath()
	case "night":
		s.resolveNight()
		s.setPlan("morning_result", []Window{s.window("morning_result", "", 0, 0, ms(s.NightTimers.PublicResultSec), nil, nil)})
	case "farewell":
		s.startOutcome()
	case "outcome":
		if s.Outcome != "" {
			s.Phase = "GAME_OVER"
			s.Plan = nil
			s.PlanIndex = 0
			s.Stage = "done"
		} else if s.BlockSource == "day" {
			s.startNight()
		} else {
			s.startDay()
		}
	case "resume_sleep":
		if len(s.ResumePlan) == 0 || s.ResumeIndex >= len(s.ResumePlan) {
			return errors.New("missing resume plan")
		}
		s.Plan = s.ResumePlan
		s.PlanIndex = s.ResumeIndex
		s.Stage = s.ResumeStage
		s.Phase = phase(s.Plan[s.PlanIndex].Kind)
		s.ResumePlan = nil
		s.ResumeIndex = 0
		s.ResumeStage = ""
	default:
		return errors.New("unknown stage")
	}
	return nil
}

// Apply is a pure transition. Storage must commit its result before publishing it.
func Apply(previous State, cmd Command, now time.Time) (State, error) {
	if err := previous.Validate(); err != nil {
		return State{}, fmt.Errorf("%w: %v", ErrInvariant, err)
	}
	if cmd.GameID != previous.GameID {
		return State{}, errors.New("wrong game")
	}
	s := Clone(previous)
	if cmd.Kind == "pause" {
		if s.Execution != "RUNNING" || s.Phase == "GAME_OVER" {
			return State{}, errors.New("cannot pause")
		}
		if w := s.currentMutable(); w != nil && w.Status == "active" && now.UnixMilli() >= w.DeadlineMS {
			if err := s.finishCurrent(now); err != nil {
				return State{}, fmt.Errorf("%w: %v", ErrInvariant, err)
			}
		}
		if w := s.currentMutable(); w != nil && w.Status == "active" {
			w.RemainingMS = max(0, w.DeadlineMS-now.UnixMilli())
			w.DeadlineMS = 0
		}
		s.DealCardVisible = false
		s.DealCardDeadlineMS = 0
		s.Execution = "PAUSED"
		s.Revision++
		return validated(s)
	}
	if cmd.Kind == "resume" {
		if s.Execution != "PAUSED" {
			return State{}, errors.New("not paused")
		}
		s.Execution = "RUNNING"
		if w := s.currentMutable(); w != nil {
			w.Status = "announcing"
			w.DeadlineMS = 0
			w.ID = s.NextWindowID
			s.NextWindowID++
			w.CueID = fmt.Sprintf("%s:%d", s.GameID, w.ID)
			if w.Kind == "night_result" {
				w.RemainingMS = w.DurationMS
			}
			if w.Kind == "intro" || w.Kind == "night_action" || w.Kind == "night_result" || w.Kind == "role_sleep" { // an extra neutral sleep precedes a repeated private announcement
				s.ResumePlan = s.Plan
				s.ResumeIndex = s.PlanIndex
				s.ResumeStage = s.Stage
				seconds := s.timers().SleepSec
				if s.NightTimers != nil {
					seconds = s.NightTimers.SleepSec
				}
				s.setPlan("resume_sleep", []Window{s.window("night_sleep", "", 0, 0, ms(seconds), nil, nil)})
			}
		}
		s.Revision++
		return validated(s)
	}
	if cmd.Kind == "adjust_timers" {
		if s.Execution != "PAUSED" || cmd.Timers == nil {
			return State{}, errors.New("timer changes require pause")
		}
		c := s.Config
		c.Timers = *cmd.Timers
		if issues := config.Validate(c); len(issues) > 0 {
			return State{}, issues
		}
		t := *cmd.Timers
		s.TimerOverrides = &t
		s.Revision++
		return validated(s)
	}
	if cmd.Kind == "abort" {
		if s.Phase == "GAME_OVER" || s.Execution == "SAFETY_STOP" {
			return State{}, errors.New("cannot abort game")
		}
		s.Outcome = "aborted"
		s.PendingKamikaze = 0
		s.DealCardVisible = false
		s.DealCardDeadlineMS = 0
		s.Plan = nil
		s.PlanIndex = 0
		s.Stage = "done"
		s.Phase = "GAME_OVER"
		s.Revision++
		return validated(s)
	}
	if s.Execution != "RUNNING" {
		return State{}, errors.New("game is not running")
	}
	if s.Phase == "GAME_OVER" {
		return State{}, errors.New("game already ended")
	}
	if s.Phase == "DEAL" {
		if cmd.Actor != s.DealSeat {
			return State{}, errors.New("wrong deal seat")
		}
		p := &s.Players[cmd.Actor-1]
		switch cmd.Kind {
		case "name":
			if p.Name != "" {
				return State{}, errors.New("name already set")
			}
			name, err := cleanName(cmd.Name)
			if err != nil {
				return State{}, err
			}
			p.Name = name
			s.DealCardVisible = true
			s.DealCardDeadlineMS = now.UnixMilli() + s.RoleCardDurationMS()
		case "card_reveal":
			if p.Name == "" || p.CardConfirmed {
				return State{}, errors.New("card unavailable")
			}
			s.DealCardVisible = true
			s.DealCardDeadlineMS = now.UnixMilli() + s.RoleCardDurationMS()
		case "tick":
			if !s.DealCardVisible || now.UnixMilli() < s.DealCardDeadlineMS {
				return State{}, errors.New("card timer not due")
			}
			s.DealCardVisible = false
			s.DealCardDeadlineMS = 0
		case "card_confirm":
			if p.Name == "" || p.CardConfirmed || !s.DealCardVisible {
				return State{}, errors.New("card unavailable")
			}
			if now.UnixMilli() >= s.DealCardDeadlineMS {
				// Commit the timeout even when confirmation arrives before tick.
				s.DealCardVisible = false
				s.DealCardDeadlineMS = 0
				break
			}
			p.CardConfirmed = true
			s.DealCardVisible = false
			s.DealCardDeadlineMS = 0
			s.DealSeat++
			if s.DealSeat > len(s.Players) {
				s.Phase = "READY"
			}
		default:
			return State{}, errors.New("invalid deal command")
		}
		s.Revision++
		return validated(s)
	}
	if s.Phase == "READY" {
		if cmd.Kind != "ready" || cmd.Actor < 1 || cmd.Actor > len(s.Players) || s.Players[cmd.Actor-1].Ready {
			return State{}, errors.New("invalid readiness")
		}
		s.Players[cmd.Actor-1].Ready = true
		all := true
		for _, p := range s.Players {
			all = all && p.Ready
		}
		if all {
			s.startAfterReady()
		}
		s.Revision++
		return validated(s)
	}
	w := s.currentMutable()
	if w == nil {
		return State{}, errors.New("no active window")
	}
	if w.Drafts == nil {
		w.Drafts = map[int]int{}
	}
	if w.Decisions == nil {
		w.Decisions = map[int]Decision{}
	}
	if cmd.WindowID != w.ID {
		return State{}, errors.New("stale window")
	}
	if w.Status == "active" && now.UnixMilli() >= w.DeadlineMS {
		if err := s.finishCurrent(now); err != nil {
			return State{}, fmt.Errorf("%w: %v", ErrInvariant, err)
		}
		s.Revision++
		return validated(s)
	}
	if cmd.Kind == "cue_finished" {
		if w.Status != "announcing" || cmd.CueID != w.CueID {
			return State{}, errors.New("stale cue")
		}
		w.Status = "active"
		w.DeadlineMS = now.UnixMilli() + w.RemainingMS
		s.Revision++
		return validated(s)
	}
	if w.Status != "active" {
		return State{}, errors.New("announcement not finished")
	}
	if cmd.Kind == "tick" {
		return State{}, errors.New("deadline not reached")
	}
	if cmd.Kind == "checkpoint" {
		w.RemainingMS = max(0, w.DeadlineMS-now.UnixMilli())
		s.Revision++
		return validated(s)
	}
	if cmd.Kind != "input" || !contains(w.Actors, cmd.Actor) {
		return State{}, errors.New("actor not allowed")
	}
	if _, done := w.Decisions[cmd.Actor]; done {
		return State{}, errors.New("decision already confirmed")
	}
	if w.Kind == "speech" || w.Kind == "defense" || w.Kind == "farewell" {
		if cmd.Action != "CONFIRM" || !s.Config.Day.SpeakerMayFinishEarly {
			return State{}, errors.New("speech cannot finish early")
		}
		if err := s.finishCurrent(now); err != nil {
			return State{}, fmt.Errorf("%w: %v", ErrInvariant, err)
		}
		s.Revision++
		return validated(s)
	}
	if w.Kind != "nomination" && w.Kind != "vote" && w.Kind != "night_action" && w.Kind != "kamikaze" {
		return State{}, errors.New("no input in this window")
	}
	options := s.choices(w, cmd.Actor)
	if len(options) == 0 {
		w.Decisions[cmd.Actor] = Decision{Reason: "no_legal_target"}
	} else {
		switch cmd.Action {
		case "PASS":
			if !s.passAllowed(w) {
				return State{}, errors.New("pass is not allowed")
			}
			w.Decisions[cmd.Actor] = Decision{Reason: "pass"}
		case "CANCEL":
			delete(w.Drafts, cmd.Actor)
		case "SEAT":
			if !contains(options, cmd.Seat) {
				return State{}, errors.New("illegal target")
			}
			w.Drafts[cmd.Actor] = cmd.Seat
		case "PREV", "NEXT":
			list := append([]int(nil), options...)
			if s.passAllowed(w) {
				list = append([]int{0}, list...)
			}
			current, selected := w.Drafts[cmd.Actor]
			index := -1
			if selected {
				for i, n := range list {
					if n == current {
						index = i
						break
					}
				}
			}
			if !selected {
				if cmd.Action == "PREV" {
					index = len(list) - 1
				} else {
					index = 0
				}
			} else if cmd.Action == "PREV" {
				index = (index - 1 + len(list)) % len(list)
			} else {
				index = (index + 1) % len(list)
			}
			w.Drafts[cmd.Actor] = list[index]
		case "CONFIRM":
			target, chosen := w.Drafts[cmd.Actor]
			if !chosen && !s.passAllowed(w) {
				return State{}, errors.New("select a target")
			}
			if !chosen || target == 0 {
				w.Decisions[cmd.Actor] = Decision{Reason: "pass"}
			} else {
				w.Decisions[cmd.Actor] = Decision{Target: target, Reason: "confirmed"}
			}
		default:
			return State{}, errors.New("unknown action")
		}
	}
	if w.Kind != "night_action" && len(w.Decisions) == len(w.Actors) {
		if err := s.finishCurrent(now); err != nil {
			return State{}, fmt.Errorf("%w: %v", ErrInvariant, err)
		}
	}
	s.Revision++
	return validated(s)
}

func (s *State) currentMutable() *Window {
	if s.PlanIndex < 0 || s.PlanIndex >= len(s.Plan) {
		return nil
	}
	return &s.Plan[s.PlanIndex]
}

func validated(s State) (State, error) {
	if err := s.Validate(); err != nil {
		return State{}, fmt.Errorf("%w: %v", ErrInvariant, err)
	}
	return s, nil
}
