package httpapi

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/match"
	"github.com/andy-ahmedov/mafia/internal/narration"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

const screenFault = "потеряна связь с тестовым экраном"

// The lab is deliberately available only with --input=simulated. It is a
// developer harness, not the public game view or a production input router.
type lab struct {
	actionMu        sync.Mutex
	service         *match.Service
	voice           *narration.Catalog
	registry        *input.Registry
	edges           <-chan input.Edge
	cancel          context.CancelFunc
	mu              sync.Mutex
	contextKey      string
	contextID       uint64
	fault           string
	runID           string
	lastHeartbeat   time.Time
	screenID        uint64
	screenConnected bool
}

type labPlayer struct {
	Seat          int            `json:"seat"`
	Name          string         `json:"name"`
	Alive         bool           `json:"alive"`
	Ready         bool           `json:"ready"`
	Role          string         `json:"role,omitempty"`
	CardConfirmed bool           `json:"cardConfirmed"`
	Controls      game.Controls  `json:"controls"`
	Draft         *int           `json:"draft,omitempty"`
	Decision      *game.Decision `json:"decision,omitempty"`
	DecisionKind  string         `json:"decisionKind,omitempty"`
	Result        string         `json:"result,omitempty"`
	Active        bool           `json:"active"`
}
type labWindow struct {
	ID          uint64                `json:"id"`
	Kind        string                `json:"kind"`
	Role        string                `json:"role,omitempty"`
	Actor       int                   `json:"actor,omitempty"`
	Actors      []int                 `json:"actors"`
	Candidates  []int                 `json:"candidates"`
	Drafts      map[int]int           `json:"drafts"`
	Decisions   map[int]game.Decision `json:"decisions"`
	Result      string                `json:"result,omitempty"`
	Status      string                `json:"status"`
	RemainingMS int64                 `json:"remainingMs"`
	DurationMS  int64                 `json:"durationMs"`
}
type labTimerSettings struct {
	Base        config.Timers `json:"base"`
	Effective   config.Timers `json:"effective"`
	Revision    uint64        `json:"revision"`
	Application string        `json:"application"`
}
type labView struct {
	Context         string            `json:"context"`
	CardRemainingMS int64             `json:"cardRemainingMs"`
	CardDurationMS  int64             `json:"cardDurationMs"`
	RoleCounts      map[string]int    `json:"roleCounts"`
	Active          bool              `json:"active"`
	GameID          string            `json:"gameId,omitempty"`
	Revision        uint64            `json:"revision"`
	Phase           string            `json:"phase,omitempty"`
	Execution       string            `json:"execution,omitempty"`
	Day             int               `json:"day"`
	Night           int               `json:"night"`
	DealSeat        int               `json:"dealSeat"`
	CardVisible     bool              `json:"cardVisible"`
	CardRole        string            `json:"cardRole,omitempty"`
	Players         []labPlayer       `json:"players"`
	FinalRoles      map[int]string    `json:"finalRoles,omitempty"`
	Window          *labWindow        `json:"window,omitempty"`
	Cue             *narration.Cue    `json:"cue,omitempty"`
	SoundCheck      narration.Clip    `json:"soundCheck"`
	PauseClip       narration.Clip    `json:"pauseClip"`
	ResumeClip      narration.Clip    `json:"resumeClip"`
	Outcome         string            `json:"outcome,omitempty"`
	Fault           string            `json:"fault,omitempty"`
	TimerSettings   *labTimerSettings `json:"timerSettings,omitempty"`
}

func newLab(ctx context.Context, store *storage.Store, registry *input.Registry) (*lab, error) {
	voice, err := narration.Load()
	if err != nil {
		return nil, fmt.Errorf("озвучка недоступна: %w", err)
	}
	service, err := match.New(ctx, store)
	if err != nil {
		return nil, err
	}
	runID, err := token()
	if err != nil {
		return nil, err
	}
	loopCtx, cancel := context.WithCancel(ctx)
	l := &lab{service: service, voice: voice, registry: registry, edges: registry.GameEvents(), cancel: cancel, runID: runID, lastHeartbeat: time.Now()}
	l.syncContext()
	go l.run(loopCtx)
	return l, nil
}

func (l *lab) close() { l.cancel() }

// Explicit ownership transfer also applies before the first SSE connection
// and between replacement streams. It cannot depend on a stream generation.
func (l *lab) releaseScreen(ctx context.Context) error {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	l.mu.Lock()
	l.screenConnected = false
	l.lastHeartbeat = time.Time{}
	l.mu.Unlock()
	return l.pauseForScreen(ctx, time.Now())
}

// A stream owns its heartbeat generation. Delayed messages from an older
// stream cannot make its replacement healthy or interrupt it.
func (l *lab) screenConnection(ctx context.Context, id uint64, connected bool) error {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	l.mu.Lock()
	if id < l.screenID || (!connected && id != l.screenID) {
		l.mu.Unlock()
		return nil
	}
	l.screenID, l.screenConnected = id, connected
	if connected {
		l.lastHeartbeat = time.Now()
		if l.fault == screenFault {
			l.fault = ""
		}
	}
	l.mu.Unlock()
	if !connected {
		return l.pauseForScreen(ctx, time.Now())
	}
	return nil
}

func (l *lab) heartbeat(ctx context.Context, id uint64, ready bool) error {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	l.mu.Lock()
	if id == 0 || id != l.screenID || !l.screenConnected {
		l.mu.Unlock()
		return nil
	}
	if ready {
		l.lastHeartbeat = time.Now()
		if l.fault == screenFault {
			l.fault = ""
		}
	} else {
		l.lastHeartbeat = time.Time{}
	}
	l.mu.Unlock()
	if !ready {
		return l.pauseForScreen(ctx, time.Now())
	}
	return nil
}

func (l *lab) screenAvailable(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return (l.screenID == 0 || l.screenConnected) && now.Sub(l.lastHeartbeat) <= 3*time.Second
}

// Caller holds actionMu, so a detected screen failure precedes later ticks.
func (l *lab) pauseForScreen(ctx context.Context, now time.Time) error {
	l.mu.Lock()
	l.fault = screenFault
	l.mu.Unlock()
	s := l.state()
	if s.GameID == "" || s.Execution != "RUNNING" || s.Phase == "GAME_OVER" {
		return nil
	}
	_, err := l.service.Dispatch(ctx, game.Command{ID: fmt.Sprintf("lab-screen:%s:%d", l.runID, now.UnixNano()), GameID: s.GameID, Kind: "pause"}, now)
	l.syncContext()
	return err
}

func (l *lab) state() game.State { return l.service.Snapshot() }

func (l *lab) stamp() string {
	s := l.state()
	l.mu.Lock()
	defer l.mu.Unlock()
	clock := int64(0)
	if s.GameID != "" && s.Execution == "RUNNING" && s.Phase != "GAME_OVER" {
		clock = time.Now().Unix()
	}
	return fmt.Sprintf("%s/%d/%s/%s/%d", s.GameID, s.Revision, s.Execution, l.fault, clock)
}

func (l *lab) project() *labView {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	l.syncContext()
	s := l.state()
	l.mu.Lock()
	fault := l.fault
	l.mu.Unlock()
	soundCheck, _ := l.voice.Standalone("sound_check")
	pauseClip, _ := l.voice.Standalone("technical_pause")
	resumeClip, _ := l.voice.Standalone("technical_resume")
	v := &labView{Active: s.GameID != "", GameID: s.GameID, Revision: s.Revision, Phase: s.Phase, Execution: s.Execution, Day: s.Day, Night: s.Night, DealSeat: s.DealSeat, CardVisible: s.Execution == "RUNNING" && s.DealCardVisible, Outcome: s.Outcome, Fault: fault, Players: []labPlayer{}, SoundCheck: soundCheck, PauseClip: pauseClip, ResumeClip: resumeClip}
	if s.GameID == "" {
		return v
	}
	v.Context = l.contextToken()
	if s.Phase != "GAME_OVER" {
		effective := s.Config.Timers
		if s.TimerOverrides != nil {
			effective = *s.TimerOverrides
		}
		v.TimerSettings = &labTimerSettings{
			Base: s.Config.Timers, Effective: effective, Revision: s.Revision,
			Application: "Карточки используют новое время со следующего открытия; дневные этапы — с нового дневного плана; голосование и оправдания — с нового круга; ночные интервалы — со следующей ночи. Уже созданные этапы и остаток текущего таймера не меняются. Результаты, последнее слово и ответ камикадзе сохраняют таймеры той ночи или круга, к которым относятся.",
		}
	}
	v.RoleCounts = map[string]int{}
	v.CardDurationMS = s.RoleCardDurationMS()
	if v.CardVisible {
		v.CardRemainingMS = max(0, s.DealCardDeadlineMS-time.Now().UnixMilli())
	}
	for _, p := range s.Players {
		player := labPlayer{Seat: p.Seat, Name: p.Name, Alive: p.Alive, Ready: p.Ready, CardConfirmed: p.CardConfirmed, Controls: s.Controls(p.Seat)}
		v.RoleCounts[p.Role]++
		if s.Phase != "DEAL" || p.CardConfirmed {
			player.Role = p.Role
		}
		projectPlayerDecision(s, &player)
		v.Players = append(v.Players, player)
	}
	if s.Phase == "GAME_OVER" {
		v.FinalRoles = map[int]string{}
		for _, p := range s.Players {
			v.FinalRoles[p.Seat] = p.Role
		}
	}
	if s.Execution == "RUNNING" && s.Phase == "DEAL" && s.DealCardVisible && s.DealSeat >= 1 && s.DealSeat <= len(s.Players) {
		v.CardRole = s.Players[s.DealSeat-1].Role
	}
	if w := s.Current(); w != nil {
		remaining := w.RemainingMS
		if w.Status == "active" && s.Execution == "RUNNING" {
			remaining = max(0, w.DeadlineMS-time.Now().UnixMilli())
		}
		v.Window = &labWindow{ID: w.ID, Kind: w.Kind, Role: w.Role, Actor: w.Actor, Actors: append([]int{}, w.Actors...), Candidates: append([]int{}, w.Candidates...), Drafts: w.Drafts, Decisions: w.Decisions, Result: w.Result, Status: w.Status, RemainingMS: remaining, DurationMS: w.DurationMS}
		if cue, err := l.voice.ForState(s); err == nil && s.Execution == "RUNNING" {
			v.Cue = cue
		} else if err != nil {
			v.Fault = err.Error()
		}
	}
	return v
}

func (l *lab) syncContext() {
	s := l.state()
	windowID := uint64(0)
	if w := s.Current(); w != nil {
		windowID = w.ID
	}
	nameReady := false
	if s.Phase == "DEAL" && s.DealSeat >= 1 && s.DealSeat <= len(s.Players) {
		nameReady = s.Players[s.DealSeat-1].Name != ""
	}
	key := fmt.Sprintf("%s/%s/%s/%d/%d/%t/%t", s.GameID, s.Execution, s.Phase, windowID, s.DealSeat, nameReady, s.DealCardVisible)
	l.mu.Lock()
	defer l.mu.Unlock()
	if key != l.contextKey {
		l.contextKey = key
		l.contextID = l.registry.ResetGameContext()
	}
}

func (l *lab) command(ctx context.Context, req command, kind string) error {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	if found, err := l.service.Receipt(ctx, req.CommandID); err != nil {
		return err
	} else if found {
		return nil
	}
	l.syncContext()
	s := l.state()
	if s.GameID == "" || req.GameID != s.GameID || req.Context == "" || req.Context != l.contextToken() {
		return errors.New("партия или этап изменились; дождитесь обновления экрана")
	}
	windowID := uint64(0)
	if w := s.Current(); w != nil {
		windowID = w.ID
	}
	if req.WindowID != windowID {
		return errors.New("игровое окно изменилось; дождитесь обновления экрана")
	}
	cmd := game.Command{ID: req.CommandID, GameID: req.GameID}
	now := time.Now()
	if kind == "resume" && !l.screenAvailable(now) {
		return errors.New("восстановите связь с тестовым экраном перед продолжением")
	}
	switch kind {
	case "name":
		if s.Phase != "DEAL" {
			return errors.New("имя можно задать только при раздаче")
		}
		cmd.Kind = "name"
		cmd.Actor = s.DealSeat
		cmd.Name = req.Name
	case "skip":
		w := s.Current()
		if w == nil || w.Status != "active" {
			return errors.New("сначала подтвердите тестовую реплику")
		}
		cmd.Kind = "tick"
		cmd.WindowID = w.ID
		now = time.UnixMilli(w.DeadlineMS)
	case "pause", "resume", "abort":
		cmd.Kind = kind
	case "adjust_timers":
		if s.Execution != "PAUSED" || s.Phase == "GAME_OVER" {
			return errors.New("таймеры можно менять только на паузе активной партии")
		}
		if req.ExpectedRevision != s.Revision {
			return errors.New("состояние партии изменилось; обновите поправки таймеров")
		}
		if req.Timers == nil {
			return errors.New("не переданы поправки таймеров")
		}
		cmd.Kind, cmd.Timers = kind, req.Timers
	default:
		return errors.New("неизвестная команда стенда")
	}
	_, err := l.service.Dispatch(ctx, cmd, now)
	if err == nil {
		l.syncContext()
	}
	return err
}

func (l *lab) finishCue(ctx context.Context, commandID string, windowID uint64, cueID string) error {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	if found, err := l.service.Receipt(ctx, commandID); err != nil {
		return err
	} else if found {
		return nil
	}
	s := l.state()
	w := s.Current()
	if s.Execution != "RUNNING" || w == nil || w.Status != "announcing" || w.ID != windowID || w.CueID != cueID {
		return errors.New("устаревшая или неактуальная реплика")
	}
	_, err := l.service.Dispatch(ctx, game.Command{ID: commandID, GameID: s.GameID, Kind: "cue_finished", WindowID: windowID, CueID: cueID}, time.Now())
	if err == nil {
		l.syncContext()
	}
	return err
}

func (l *lab) start(ctx context.Context, c config.GameConfig, commandID string) error {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	devices := l.registry.Snapshot()
	if devices.Fault != "" {
		return errors.New("исправьте неисправность ввода до начала теста")
	}
	for seat := 1; seat <= c.PlayerCount; seat++ {
		found := false
		for _, d := range devices.Devices {
			if d.ConnectionID == fmt.Sprintf("sim-%02d", seat) && d.Supported && d.ProfileID != "" {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("виртуальный пульт P%02d не готов", seat)
		}
	}
	if profile, ok := l.registry.Profiles()["sim:gamepad"]; !ok {
		return errors.New("нет профиля виртуальных кнопок")
	} else if profile.Mode == "numbers" {
		for seat := 1; seat <= c.PlayerCount; seat++ {
			found := false
			for _, action := range profile.Mapping {
				if action == fmt.Sprintf("SEAT_%d", seat) {
					found = true
					break
				}
			}
			if !found {
				return fmt.Errorf("профиль пульта не выбирает место %d", seat)
			}
		}
	}
	_, err := l.service.Create(ctx, c, commandID, nil)
	if err == nil {
		l.syncContext()
	}
	return err
}

func (l *lab) handleEdge(ctx context.Context, e input.Edge) {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	l.syncContext()
	l.mu.Lock()
	contextID := l.contextID
	l.mu.Unlock()
	if e.ContextID != contextID {
		return
	}
	seat, err := strconv.Atoi(strings.TrimPrefix(e.ConnectionID, "sim-"))
	if err != nil || fmt.Sprintf("sim-%02d", seat) != e.ConnectionID {
		return
	}
	s := l.state()
	if s.GameID == "" || s.Execution != "RUNNING" || seat < 1 || seat > len(s.Players) {
		return
	}
	cmd := game.Command{ID: fmt.Sprintf("lab:%s:%s:%d:%d", l.runID, e.ConnectionID, e.Sequence, e.ContextID), GameID: s.GameID, Actor: seat}
	switch s.Phase {
	case "DEAL":
		if seat != s.DealSeat || s.Players[seat-1].Name == "" {
			return
		}
		if e.Action == "CONFIRM" {
			cmd.Kind = "card_confirm"
		} else if e.Action == "CANCEL" {
			cmd.Kind = "card_reveal"
		} else {
			return
		}
	case "READY":
		if e.Action != "CONFIRM" {
			return
		}
		cmd.Kind = "ready"
	default:
		w := s.Current()
		if w == nil {
			return
		}
		cmd.Kind = "input"
		cmd.WindowID = w.ID
		if strings.HasPrefix(e.Action, "SEAT_") {
			cmd.Action = "SEAT"
			cmd.Seat, err = strconv.Atoi(strings.TrimPrefix(e.Action, "SEAT_"))
			if err != nil {
				return
			}
		} else {
			cmd.Action = e.Action
		}
	}
	if _, err = l.service.Dispatch(ctx, cmd, e.At); err == nil {
		l.syncContext()
	}
}

func (l *lab) run(ctx context.Context) {
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case edge := <-l.edges:
			l.handleEdge(ctx, edge)
		case now := <-ticker.C:
			l.tick(ctx, now)
		}
	}
}

func (l *lab) tick(ctx context.Context, now time.Time) {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()

	s := l.state()
	if s.GameID == "" || s.Execution != "RUNNING" || s.Phase == "GAME_OVER" {
		return
	}
	d := l.registry.Snapshot()
	fault := d.Fault
	if _, err := l.voice.ForState(s); err != nil {
		fault = err.Error()
	}
	if !l.screenAvailable(now) {
		fault = screenFault
	}
	for seat := 1; seat <= len(s.Players) && fault == ""; seat++ {
		found := false
		for _, device := range d.Devices {
			if device.ConnectionID == fmt.Sprintf("sim-%02d", seat) {
				found = true
				break
			}
		}
		if !found {
			fault = "отключён назначенный виртуальный пульт"
		}
	}
	if fault != "" {
		l.mu.Lock()
		l.fault = fault
		l.mu.Unlock()
		_, _ = l.service.Dispatch(ctx, game.Command{ID: fmt.Sprintf("lab-safety:%s:%d", l.runID, now.UnixNano()), GameID: s.GameID, Kind: "pause"}, now)
		l.syncContext()
		return
	}
	l.mu.Lock()
	l.fault = ""
	l.mu.Unlock()
	if err := l.service.Advance(ctx, now); err != nil && err.Error() != "stale window" {
		l.mu.Lock()
		l.fault = err.Error()
		l.mu.Unlock()
	}
	l.syncContext()
}
