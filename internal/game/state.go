package game

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
	"time"
	"unicode"

	"github.com/andy-ahmedov/mafia/internal/config"
)

const SchemaVersion = 1

var ErrInvariant = errors.New("game invariant violated")

type Player struct {
	Seat          int    `json:"seat"`
	Name          string `json:"name"`
	Role          string `json:"role"`
	Alive         bool   `json:"alive"`
	CardConfirmed bool   `json:"cardConfirmed"`
	Ready         bool   `json:"ready"`
}

type Decision struct {
	Target int    `json:"target"` // 0 means an explicit pass or a timeout
	Reason string `json:"reason"` // confirmed, pass, timeout_no_vote, no_legal_target
}

type Window struct {
	ID          uint64           `json:"id"`
	Kind        string           `json:"kind"`
	Role        string           `json:"role,omitempty"`
	Actor       int              `json:"actor,omitempty"`
	Round       int              `json:"round,omitempty"`
	CueID       string           `json:"cueId"`
	Status      string           `json:"status"` // announcing or active
	DurationMS  int64            `json:"durationMs"`
	RemainingMS int64            `json:"remainingMs"`
	DeadlineMS  int64            `json:"deadlineMs,omitempty"`
	Actors      []int            `json:"actors,omitempty"`
	Candidates  []int            `json:"candidates,omitempty"`
	Drafts      map[int]int      `json:"drafts,omitempty"`
	Decisions   map[int]Decision `json:"decisions,omitempty"`
	Result      string           `json:"result,omitempty"` // private check result, never a public DTO
}

type Death struct {
	Seat   int    `json:"seat"`
	Day    int    `json:"day"`
	Night  int    `json:"night"`
	Source string `json:"source"`
}

type VoteRecord struct {
	Day        int              `json:"day"`
	Round      int              `json:"round"`
	Candidates []int            `json:"candidates"`
	Votes      map[int]Decision `json:"votes"`
}

type State struct {
	SchemaVersion      int                         `json:"schemaVersion"`
	RulesVersion       string                      `json:"rulesVersion"`
	GameID             string                      `json:"gameId"`
	Revision           uint64                      `json:"revision"`
	Config             config.GameConfig           `json:"config"`
	TimerOverrides     *config.Timers              `json:"timerOverrides,omitempty"`
	NightTimers        *config.Timers              `json:"nightTimers,omitempty"`
	VoteTimers         *config.Timers              `json:"voteTimers,omitempty"`
	Players            []Player                    `json:"players"`
	Execution          string                      `json:"execution"` // RUNNING, PAUSED, SAFETY_STOP
	Phase              string                      `json:"phase"`
	Day                int                         `json:"day"`
	Night              int                         `json:"night"`
	DealSeat           int                         `json:"dealSeat"`
	DealCardVisible    bool                        `json:"dealCardVisible"`
	DealCardDeadlineMS int64                       `json:"dealCardDeadlineMs,omitempty"`
	Plan               []Window                    `json:"plan"`
	PlanIndex          int                         `json:"planIndex"`
	Stage              string                      `json:"stage"`
	NextWindowID       uint64                      `json:"nextWindowId"`
	Round              int                         `json:"round"`
	Ballot             []int                       `json:"ballot,omitempty"`
	CurrentVoters      []int                       `json:"currentVoters,omitempty"`
	CurrentVotes       map[int]Decision            `json:"currentVotes,omitempty"`
	Nominations        map[int]int                 `json:"nominations,omitempty"`
	NightAlive         []int                       `json:"nightAlive,omitempty"`
	NightActions       map[string]map[int]Decision `json:"nightActions,omitempty"`
	NightResolved      bool                        `json:"nightResolved"`
	DoctorPrevious     int                         `json:"doctorPrevious"`
	DoctorSelfHeals    int                         `json:"doctorSelfHeals"`
	ImmortalCharges    *int                        `json:"immortalCharges,omitempty"`
	KamikazeUsed       bool                        `json:"kamikazeUsed"`
	PendingKamikaze    int                         `json:"pendingKamikaze"`
	BlockSource        string                      `json:"blockSource,omitempty"`
	BlockDeaths        []int                       `json:"blockDeaths,omitempty"`
	Outcome            string                      `json:"outcome,omitempty"`
	Deaths             []Death                     `json:"deaths,omitempty"`
	Votes              []VoteRecord                `json:"votes,omitempty"`
	ResumePlan         []Window                    `json:"resumePlan,omitempty"`
	ResumeIndex        int                         `json:"resumeIndex,omitempty"`
	ResumeStage        string                      `json:"resumeStage,omitempty"`
}

type Command struct {
	ID       string         `json:"id"`
	GameID   string         `json:"gameId"`
	Kind     string         `json:"kind"`
	WindowID uint64         `json:"windowId,omitempty"`
	Actor    int            `json:"actor,omitempty"` // supplied only by a trusted internal adapter
	Name     string         `json:"name,omitempty"`
	Action   string         `json:"action,omitempty"` // PREV, NEXT, SEAT, CANCEL, CONFIRM, PASS
	Seat     int            `json:"seat,omitempty"`
	CueID    string         `json:"cueId,omitempty"`
	Timers   *config.Timers `json:"timers,omitempty"`
}

func Create(c config.GameConfig, gameID string, source io.Reader) (State, error) {
	if issues := config.Validate(c); len(issues) != 0 {
		return State{}, issues
	}
	if gameID == "" {
		return State{}, errors.New("empty game ID")
	}
	if source == nil {
		source = rand.Reader
	}
	roles := make([]string, 0, c.PlayerCount)
	for _, item := range []struct {
		name  string
		count int
	}{{"civilian", c.Roles.Civilian}, {"mafia", c.Roles.Mafia}, {"doctor", c.Roles.Doctor}, {"detective", c.Roles.Detective}, {"kamikaze", c.Roles.Kamikaze}, {"maniac", c.Roles.Maniac}, {"don", c.Roles.Don}, {"immortal", c.Roles.Immortal}} {
		for i := 0; i < item.count; i++ {
			roles = append(roles, item.name)
		}
	}
	for i := len(roles) - 1; i > 0; i-- {
		n, err := rand.Int(source, big.NewInt(int64(i+1)))
		if err != nil {
			return State{}, err
		}
		roles[i], roles[n.Int64()] = roles[n.Int64()], roles[i]
	}
	s := State{SchemaVersion: SchemaVersion, RulesVersion: c.RulesVersion, GameID: gameID, Revision: 1, Config: c, Execution: "RUNNING", Phase: "DEAL", DealSeat: 1, Players: make([]Player, c.PlayerCount), NextWindowID: 1, Nominations: map[int]int{}, NightActions: map[string]map[int]Decision{}}
	for i, role := range roles {
		s.Players[i] = Player{Seat: i + 1, Role: role, Alive: true}
	}
	if c.Immortal.Charges != nil {
		n := *c.Immortal.Charges
		s.ImmortalCharges = &n
	}
	return s, nil
}

func Clone(s State) State {
	b, _ := json.Marshal(s)
	var out State
	_ = json.Unmarshal(b, &out)
	return out
}

func (s State) Current() *Window {
	if s.PlanIndex < 0 || s.PlanIndex >= len(s.Plan) {
		return nil
	}
	w := s.Plan[s.PlanIndex]
	return &w
}

func (s State) Validate() error {
	if s.SchemaVersion != SchemaVersion || s.RulesVersion != config.RulesVersion || s.Config.RulesVersion != s.RulesVersion {
		return errors.New("unsupported game schema or rules version")
	}
	if s.GameID == "" || len(s.Players) != s.Config.PlayerCount {
		return errors.New("invalid game identity or player count")
	}
	if issues := config.Validate(s.Config); len(issues) > 0 {
		return issues
	}
	for _, timers := range []*config.Timers{s.TimerOverrides, s.NightTimers, s.VoteTimers} {
		if timers != nil {
			c := s.Config
			c.Timers = *timers
			if issues := config.Validate(c); len(issues) > 0 {
				return issues
			}
		}
	}
	counts := map[string]int{}
	for i, p := range s.Players {
		if p.Seat != i+1 {
			return errors.New("non-unique or unordered seat")
		}
		counts[p.Role]++
	}
	r := s.Config.Roles
	for _, x := range []struct {
		name  string
		count int
	}{{"civilian", r.Civilian}, {"mafia", r.Mafia}, {"doctor", r.Doctor}, {"detective", r.Detective}, {"kamikaze", r.Kamikaze}, {"maniac", r.Maniac}, {"don", r.Don}, {"immortal", r.Immortal}} {
		if counts[x.name] != x.count {
			return fmt.Errorf("role count mismatch: %s", x.name)
		}
	}
	if s.Execution != "RUNNING" && s.Execution != "PAUSED" && s.Execution != "SAFETY_STOP" {
		return errors.New("invalid execution")
	}
	if s.Day < 0 || s.Night < 0 || s.DealSeat < 1 || s.DealSeat > len(s.Players)+1 {
		return errors.New("invalid day, night or deal seat")
	}
	if s.DealCardVisible && (s.Phase != "DEAL" || s.Execution != "RUNNING" || s.DealCardDeadlineMS <= 0) {
		return errors.New("invalid private card window")
	}
	if s.PendingKamikaze != 0 {
		p := s.player(s.PendingKamikaze)
		if p == nil || p.Role != "kamikaze" || p.Alive || s.KamikazeUsed {
			return errors.New("invalid pending kamikaze")
		}
	}
	if s.Config.Immortal.Charges != nil {
		if s.ImmortalCharges == nil || *s.ImmortalCharges < 0 || *s.ImmortalCharges > *s.Config.Immortal.Charges {
			return errors.New("invalid immortal charges")
		}
	} else if s.ImmortalCharges != nil {
		return errors.New("unexpected immortal charges")
	}
	if s.DoctorSelfHeals < 0 || (s.Config.Doctor.SelfHealLimit != nil && s.DoctorSelfHeals > *s.Config.Doctor.SelfHealLimit) {
		return errors.New("invalid doctor self-heal count")
	}
	if s.DoctorPrevious < 0 || s.DoctorPrevious > len(s.Players) {
		return errors.New("invalid doctor history")
	}
	seenDeaths := map[int]bool{}
	for _, death := range s.Deaths {
		if death.Seat < 1 || death.Seat > len(s.Players) || seenDeaths[death.Seat] || s.Players[death.Seat-1].Alive {
			return errors.New("invalid death history")
		}
		seenDeaths[death.Seat] = true
	}
	for _, p := range s.Players {
		if !p.Alive && !seenDeaths[p.Seat] {
			return errors.New("dead player without history")
		}
	}
	if s.Outcome != "" && s.Outcome != "city" && s.Outcome != "mafia" && s.Outcome != "maniac" && s.Outcome != "draw_all_dead" && s.Outcome != "draw_max_days" && s.Outcome != "aborted" {
		return errors.New("invalid outcome")
	}
	if s.Phase == "GAME_OVER" && (s.Outcome == "" || s.Current() != nil) {
		return errors.New("invalid terminal state")
	}
	if s.Outcome != "" && s.PendingKamikaze != 0 {
		return errors.New("outcome before pending ability")
	}
	if s.PlanIndex < 0 || s.PlanIndex > len(s.Plan) {
		return errors.New("invalid plan index")
	}
	if s.Phase != "DEAL" && s.Phase != "READY" && s.Phase != "GAME_OVER" && s.Current() == nil {
		return errors.New("active phase without window")
	}
	return s.validatePlans()
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if len([]rune(name)) < 1 || len([]rune(name)) > 30 {
		return "", errors.New("имя: 1…30 символов")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errors.New("управляющий символ в имени")
		}
	}
	return name, nil
}

func ms(sec int) int64 { return int64(sec) * int64(time.Second/time.Millisecond) }
