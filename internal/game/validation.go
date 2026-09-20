package game

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// validatePlans checks stored references before choices, night resolution or a
// resumed plan can index Players. Past windows are retained in snapshots too:
// their references must be valid, but their actors may since have died.
func (s State) validatePlans() error {
	if s.Revision == 0 || s.NextWindowID == 0 {
		return errors.New("invalid revision or next window ID")
	}
	if s.Phase == "DEAL" && s.DealSeat > len(s.Players) {
		return errors.New("deal seat outside players")
	}
	if s.Round < 0 {
		return errors.New("invalid voting round")
	}
	switch s.Phase {
	case "DEAL", "READY":
		if len(s.Plan) != 0 || s.PlanIndex != 0 || s.Stage != "" {
			return errors.New("setup phase with game plan")
		}
	case "GAME_OVER":
		if len(s.Plan) != 0 || s.Stage != "done" {
			return errors.New("terminal state with game plan")
		}
	default:
		w := s.Current()
		if w == nil || s.Phase != phase(w.Kind) {
			return errors.New("phase does not match current window")
		}
	}
	if s.ResumeIndex < 0 || (len(s.ResumePlan) > 0 && s.ResumeIndex >= len(s.ResumePlan)) {
		return errors.New("invalid resume index")
	}
	if s.Stage == "resume_sleep" {
		if len(s.ResumePlan) == 0 || s.ResumeStage == "resume_sleep" {
			return errors.New("missing or recursive resume plan")
		}
	} else if len(s.ResumePlan) > 0 && s.Phase != "GAME_OVER" {
		return errors.New("resume plan outside resume sleep")
	}
	// Older aborted snapshots may retain a dormant resume plan. Validate it,
	// without treating it as an active timer or rejecting an otherwise valid abort.
	if len(s.ResumePlan) == 0 && (s.ResumeIndex != 0 || s.ResumeStage != "") {
		return errors.New("resume metadata without plan")
	}
	seen := map[uint64]bool{}
	for _, p := range []struct {
		name, stage string
		windows     []Window
		index       int
		suspended   bool
	}{
		{"plan", s.Stage, s.Plan, s.PlanIndex, false},
		{"resumePlan", s.ResumeStage, s.ResumePlan, s.ResumeIndex, true},
	} {
		for i := range p.windows {
			w := &p.windows[i]
			if w.ID == 0 || w.ID >= s.NextWindowID || seen[w.ID] {
				return fmt.Errorf("%s[%d]: invalid or duplicate window ID", p.name, i)
			}
			seen[w.ID] = true
			if err := s.validateWindow(w, p.stage, i >= p.index); err != nil {
				return fmt.Errorf("%s[%d]: %w", p.name, i, err)
			}
			if i == p.index && !p.suspended && s.Execution == "RUNNING" && w.Status == "active" && w.DeadlineMS == 0 {
				return fmt.Errorf("%s[%d]: active window without deadline", p.name, i)
			}
			if i > p.index && (w.Status != "announcing" || len(w.Decisions) > 0 || len(w.Drafts) > 0) {
				return fmt.Errorf("%s[%d]: future window already used", p.name, i)
			}
			if strings.HasSuffix(w.Kind, "_feedback") {
				if i == 0 {
					return errors.New("feedback without source window")
				}
				prev := p.windows[i-1]
				if w.Kind != prev.Kind+"_feedback" || w.Actor != prev.Actor || w.Round != prev.Round || !maps.Equal(w.Decisions, prev.Decisions) {
					return errors.New("feedback does not match accepted decisions")
				}
			}
		}
		if p.stage == "night" && (s.NightTimers == nil || s.Night < 1) {
			return errors.New("night plan without night timers or number")
		}
	}
	return s.validateReferences()
}

func stageAllows(stage, kind string) bool {
	switch stage {
	case "start":
		return kind == "game_start" || kind == "night_sleep" || kind == "intro" || kind == "role_sleep" || kind == "intro_morning"
	case "intro":
		return kind == "intro" || kind == "night_sleep" || kind == "role_sleep" || kind == "intro_morning"
	case "day_pre":
		return kind == "speech" || kind == "discussion" || kind == "nomination" || kind == "nomination_feedback"
	case "vote":
		return kind == "runoff_discussion" || kind == "defense" || kind == "vote" || kind == "vote_feedback"
	case "night":
		return kind == "night_sleep" || kind == "night_action" || kind == "night_result" || kind == "role_sleep"
	case "resume_sleep":
		return kind == "night_sleep"
	case "day_result", "morning_result", "kamikaze", "farewell", "outcome":
		return kind == stage
	}
	return false
}

func (s State) validateSeats(seats []int) error {
	seen := map[int]bool{}
	for _, seat := range seats {
		if s.player(seat) == nil || seen[seat] {
			return errors.New("invalid or duplicate seat")
		}
		seen[seat] = true
	}
	return nil
}

func (s State) validateDecision(d Decision) error {
	switch d.Reason {
	case "confirmed":
		if s.player(d.Target) == nil {
			return errors.New("confirmed decision without valid target")
		}
	case "pass", "timeout_no_vote", "no_legal_target":
		if d.Target != 0 {
			return errors.New("uncounted decision with target")
		}
	default:
		return errors.New("unknown decision reason")
	}
	return nil
}

func (s State) nightActor(role string, actor int) bool {
	p := s.player(actor)
	return p != nil && contains(s.NightAlive, actor) && ((role == "mafia" && faction(p.Role) == "mafia") || p.Role == role)
}

func (s State) validateWindow(w *Window, stage string, pending bool) error {
	if !stageAllows(stage, w.Kind) {
		return errors.New("unknown window kind or incompatible stage")
	}
	if w.CueID != fmt.Sprintf("%s:%d", s.GameID, w.ID) {
		return errors.New("invalid cue identity")
	}
	if w.Status != "active" && w.Status != "announcing" {
		return errors.New("invalid window status")
	}
	// A queued clock sample can predate cue_finished; older snapshots may
	// therefore have remaining time slightly above the nominal duration.
	if w.DurationMS < 0 || w.RemainingMS < 0 || w.DeadlineMS < 0 || (w.Status == "announcing" && w.DeadlineMS != 0) {
		return errors.New("invalid window timer")
	}
	if w.Round < 0 || w.Actor < 0 || w.Actor > len(s.Players) {
		return errors.New("invalid window actor or round")
	}
	if err := s.validateSeats(w.Actors); err != nil {
		return fmt.Errorf("actors: %w", err)
	}
	if err := s.validateSeats(w.Candidates); err != nil {
		return fmt.Errorf("candidates: %w", err)
	}
	action := w.Kind == "nomination" || w.Kind == "vote" || w.Kind == "night_action" || w.Kind == "kamikaze"
	feedback := w.Kind == "nomination_feedback" || w.Kind == "vote_feedback"
	switch w.Kind {
	case "speech", "defense", "nomination", "farewell", "kamikaze":
		if w.Actor == 0 || len(w.Actors) != 1 || w.Actors[0] != w.Actor {
			return errors.New("invalid single-player window")
		}
	case "vote":
		if len(w.Actors) == 0 || (w.Actor != 0 && (len(w.Actors) != 1 || w.Actors[0] != w.Actor)) {
			return errors.New("invalid voting actors")
		}
		if !slices.Equal(w.Candidates, s.Ballot) {
			return errors.New("voting window does not match ballot")
		}
		for _, actor := range w.Actors {
			if !contains(s.CurrentVoters, actor) || (!s.Config.Voting.CandidatesMayVote && contains(s.Ballot, actor)) {
				return errors.New("actor is not an eligible voter")
			}
		}
	case "night_action":
		if w.Actor != 0 {
			return errors.New("unexpected single night actor")
		}
	default:
		if len(w.Actors) > 0 || (!feedback && w.Actor != 0) {
			return errors.New("input in noninteractive window")
		}
	}
	if w.Kind == "night_action" || w.Kind == "night_result" || w.Kind == "role_sleep" {
		if !s.hasNightRole(w.Role) || (w.Kind == "night_result" && w.Role != "detective" && w.Role != "don") {
			return errors.New("invalid night role")
		}
	} else if w.Kind == "intro" {
		if w.Role != "mafia" {
			return errors.New("invalid introduction role")
		}
	} else if w.Role != "" {
		return errors.New("unexpected window role")
	}
	if !action && (len(w.Candidates) > 0 || len(w.Drafts) > 0 || (!feedback && len(w.Decisions) > 0)) {
		return errors.New("choices in noninteractive window")
	}
	for _, actor := range w.Actors {
		p := s.player(actor) // validateSeats above proved all indices valid.
		if w.Kind == "night_action" && !s.nightActor(w.Role, actor) {
			return errors.New("actor cannot act for night role")
		}
		if !pending {
			continue
		}
		switch w.Kind {
		case "kamikaze":
			if p.Alive || p.Role != "kamikaze" || actor != s.PendingKamikaze || s.KamikazeUsed {
				return errors.New("invalid kamikaze window actor")
			}
		case "farewell":
			if p.Alive || !contains(s.BlockDeaths, actor) {
				return errors.New("invalid farewell actor")
			}
		default:
			if !p.Alive {
				return errors.New("dead actor in pending window")
			}
		}
	}
	if w.Kind == "night_action" {
		for _, target := range w.Candidates {
			if !contains(s.NightAlive, target) {
				return errors.New("night target outside night participants")
			}
		}
	}
	for actor, target := range w.Drafts {
		if !action || !contains(w.Actors, actor) {
			return errors.New("draft from nonparticipant")
		}
		if target == 0 {
			if !s.passAllowed(w) {
				return errors.New("pass draft is forbidden")
			}
		} else if !contains(w.Candidates, target) || (pending && !contains(s.choices(w, actor), target)) {
			return errors.New("illegal draft target")
		}
	}
	for actor, d := range w.Decisions {
		if s.player(actor) == nil || (!feedback && !contains(w.Actors, actor)) {
			return errors.New("decision from nonparticipant")
		}
		if err := s.validateDecision(d); err != nil {
			return err
		}
		if feedback {
			continue
		} // Checked against the preceding decision window.
		if !action {
			return errors.New("decision in noninteractive window")
		}
		if pending && d.Reason == "no_legal_target" && len(s.choices(w, actor)) != 0 {
			return errors.New("no-legal-target decision with legal choices")
		}
		if d.Reason == "pass" && !s.passAllowed(w) {
			return errors.New("pass is forbidden")
		}
		if d.Reason == "confirmed" && (!contains(w.Candidates, d.Target) || (pending && !contains(s.choices(w, actor), d.Target))) {
			return errors.New("illegal confirmed target")
		}
	}
	if w.Result != "" {
		if w.Kind != "night_result" {
			return errors.New("private result outside result window")
		}
		valid := w.Result == "not_performed"
		if w.Role == "don" {
			valid = valid || w.Result == "detective" || w.Result == "not_detective"
		} else {
			valid = valid || w.Result == "mafia" || w.Result == "not_mafia" || w.Result == "city" || w.Result == "maniac"
		}
		if !valid {
			return errors.New("unknown private result")
		}
	}
	return nil
}

func (s State) validateReferences() error {
	for _, list := range []struct {
		name  string
		seats []int
	}{
		{"ballot", s.Ballot}, {"current voters", s.CurrentVoters}, {"night participants", s.NightAlive}, {"block deaths", s.BlockDeaths},
	} {
		if err := s.validateSeats(list.seats); err != nil {
			return fmt.Errorf("%s: %w", list.name, err)
		}
	}
	for _, seat := range s.BlockDeaths {
		if s.Players[seat-1].Alive {
			return errors.New("living player in block deaths")
		}
	}
	for seat, count := range s.Nominations {
		if s.player(seat) == nil || count < 0 || count > len(s.Players) {
			return errors.New("invalid nomination count")
		}
	}
	for actor, d := range s.CurrentVotes {
		if !contains(s.CurrentVoters, actor) {
			return errors.New("current vote from nonparticipant")
		}
		if err := s.validateDecision(d); err != nil {
			return fmt.Errorf("current vote: %w", err)
		}
		// CurrentVotes can retain the previous day after startDay clears Ballot.
		if s.Stage == "vote" && d.Reason == "confirmed" && !contains(s.Ballot, d.Target) {
			return errors.New("current vote outside ballot")
		}
	}
	for _, v := range s.Votes {
		if v.Day < 1 || v.Day > s.Day || v.Round < 1 {
			return errors.New("invalid vote history day or round")
		}
		if err := s.validateSeats(v.Candidates); err != nil {
			return fmt.Errorf("vote history: %w", err)
		}
		for actor, d := range v.Votes {
			if s.player(actor) == nil {
				return errors.New("invalid historical voter")
			}
			if err := s.validateDecision(d); err != nil {
				return fmt.Errorf("vote history: %w", err)
			}
			if d.Reason == "confirmed" && !contains(v.Candidates, d.Target) {
				return errors.New("historical vote outside ballot")
			}
		}
	}
	for role, decisions := range s.NightActions {
		if !s.hasNightRole(role) {
			return errors.New("unknown night action role")
		}
		for actor, d := range decisions {
			if !s.nightActor(role, actor) {
				return errors.New("night decision from nonparticipant")
			}
			if err := s.validateDecision(d); err != nil {
				return fmt.Errorf("night decision: %w", err)
			}
			if d.Reason == "confirmed" && (!contains(s.NightAlive, d.Target) || (role == "mafia" && faction(s.Players[d.Target-1].Role) == "mafia") || (role != "doctor" && actor == d.Target)) {
				return errors.New("illegal night decision target")
			}
			if d.Reason == "pass" && !s.Config.Night.AllowPass {
				return errors.New("night pass is forbidden")
			}
		}
	}
	return nil
}
