package httpapi

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/andy-ahmedov/mafia/internal/game"
)

func (l *lab) contextToken() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return fmt.Sprintf("%s:%d", l.runID, l.contextID)
}

// semanticInput is a testing adapter, not HID emulation. It shares the engine
// and persistence with raw input, but deliberately bypasses button calibration.
func (l *lab) semanticInput(ctx context.Context, req command) error {
	l.actionMu.Lock()
	defer l.actionMu.Unlock()
	if found, err := l.service.Receipt(ctx, req.CommandID); err != nil {
		return err
	} else if found {
		return nil
	}
	l.syncContext()
	if req.Context == "" || req.Context != l.contextToken() {
		return errors.New("этап изменился; дождитесь обновления экрана")
	}
	seat, err := strconv.Atoi(strings.TrimPrefix(req.ConnectionID, "sim-"))
	if err != nil || fmt.Sprintf("sim-%02d", seat) != req.ConnectionID {
		return errors.New("неизвестный виртуальный пульт")
	}
	connected := false
	for _, d := range l.registry.Snapshot().Devices {
		if d.ConnectionID == req.ConnectionID && d.Supported {
			connected = true
		}
	}
	if !connected {
		return errors.New("виртуальный пульт отключён")
	}
	s := l.state()
	controls := s.Controls(seat)
	if !slices.Contains(controls.Actions, req.Action) {
		return errors.New("действие сейчас недоступно")
	}
	cmd := game.Command{ID: req.CommandID, GameID: s.GameID, Actor: seat}
	switch req.Action {
	case "ready":
		cmd.Kind = "ready"
	case "reveal":
		cmd.Kind = "card_reveal"
	case "confirm":
		if s.Phase == "DEAL" {
			cmd.Kind = "card_confirm"
		} else {
			cmd.Kind = "input"
			cmd.Action = "CONFIRM"
		}
	case "select":
		if !slices.Contains(controls.Targets, req.Target) {
			return errors.New("эту цель нельзя выбрать")
		}
		cmd.Kind = "input"
		cmd.Action = "SEAT"
		cmd.Seat = req.Target
	case "clear":
		cmd.Kind = "input"
		cmd.Action = "CANCEL"
	case "pass":
		cmd.Kind = "input"
		cmd.Action = "PASS"
	case "finish":
		cmd.Kind = "input"
		cmd.Action = "CONFIRM"
	}
	if w := s.Current(); w != nil {
		cmd.WindowID = w.ID
	}
	_, err = l.service.Dispatch(ctx, cmd, time.Now())
	l.syncContext()
	return err
}

func projectPlayerDecision(s game.State, p *labPlayer) {
	if s.Phase == "DEAL" {
		p.Active = p.Seat == s.DealSeat
		return
	}
	if s.Phase == "READY" {
		p.Active = !p.Ready
		return
	}
	current := s.Current()
	if current == nil {
		return
	}
	p.Active = slices.Contains(current.Actors, p.Seat)
	// Only decisions from this phase group are shown. Sequential voters retain
	// their accepted decision while subsequent voters in the same round act.
	for i := 0; i <= s.PlanIndex && i < len(s.Plan); i++ {
		w := s.Plan[i]
		kind := current.Kind
		if kind == "vote_feedback" {
			kind = "vote"
		}
		if kind == "nomination_feedback" {
			kind = "nomination"
		}
		same := w.Kind == kind && w.Role == current.Role && w.Round == current.Round
		if current.Kind == "night_result" || current.Kind == "role_sleep" {
			same = w.Kind == "night_action" && w.Role == current.Role
		}
		if !same {
			continue
		}
		if d, ok := w.Decisions[p.Seat]; ok {
			value := d
			p.Decision = &value
			p.DecisionKind = w.Kind
		}
		if w.ID == current.ID {
			if d, ok := w.Drafts[p.Seat]; ok {
				value := d
				p.Draft = &value
			}
		}
	}
	if p.Decision != nil {
		p.Active = false
	}
	if current.Kind == "night_result" && p.Decision != nil {
		p.Result = current.Result
	}
}
