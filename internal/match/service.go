package match

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"sync"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

// Service serializes trusted game commands. It is not exposed through HTTP yet.
type Service struct {
	mu             sync.Mutex
	store          *storage.Store
	state          game.State
	lastCheckpoint time.Time
}

func New(ctx context.Context, store *storage.Store) (*Service, error) {
	s, found, err := store.ActiveGame(ctx)
	if err != nil {
		return nil, err
	}
	if found {
		// Elapsed wall time during shutdown never advances a phase.
		s.Execution = "PAUSED"
		s.DealCardVisible = false
		s.DealCardDeadlineMS = 0
		if s.PlanIndex < len(s.Plan) {
			w := &s.Plan[s.PlanIndex]
			w.DeadlineMS = 0
			if w.Status == "active" {
				w.Status = "announcing"
			}
			if w.Kind == "night_result" {
				w.RemainingMS = w.DurationMS
			}
		}
	}
	return &Service{store: store, state: s}, nil
}

func (m *Service) Snapshot() game.State { m.mu.Lock(); defer m.mu.Unlock(); return game.Clone(m.state) }

func (m *Service) Receipt(ctx context.Context, commandID string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.state.GameID == "" {
		return false, nil
	}
	_, found, err := m.store.Receipt(ctx, m.state.GameID, commandID)
	return found, err
}

func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (m *Service) Create(ctx context.Context, c config.GameConfig, commandID string, source io.Reader) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if commandID == "" {
		return "", errors.New("missing command identity")
	}
	if prior, found, err := m.store.CreationReceipt(ctx, commandID); err != nil {
		return "", err
	} else if found {
		return prior.GameID, nil
	}
	if m.state.GameID != "" && m.state.Phase != "GAME_OVER" {
		return "", errors.New("active game already loaded")
	}
	id, err := randomID()
	if err != nil {
		return "", err
	}
	s, err := game.Create(c, id, source)
	if err != nil {
		return "", err
	}
	if err = m.store.CreateGame(ctx, s, commandID); err != nil {
		return "", err
	}
	m.state = s
	return id, nil
}

func (m *Service) Dispatch(ctx context.Context, cmd game.Command, now time.Time) (storage.Receipt, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if cmd.ID == "" || cmd.GameID == "" {
		return storage.Receipt{}, errors.New("missing command identity")
	}
	prior, found, err := m.store.Receipt(ctx, cmd.GameID, cmd.ID)
	if err != nil {
		m.state.Execution = "SAFETY_STOP"
		return storage.Receipt{}, err
	}
	if found {
		return prior, nil
	} // before checking stale phase/context
	if cmd.GameID != m.state.GameID {
		return storage.Receipt{}, errors.New("wrong game")
	}
	if m.state.Execution == "SAFETY_STOP" {
		return storage.Receipt{}, errors.New("game safety stopped")
	}
	next, err := game.Apply(m.state, cmd, now)
	if err != nil {
		if errors.Is(err, game.ErrInvariant) {
			m.state.Execution = "SAFETY_STOP"
		}
		return storage.Receipt{}, err
	}
	if err = m.store.CommitGame(ctx, m.state.Revision, next, cmd.ID); err != nil {
		m.state.Execution = "SAFETY_STOP"
		return storage.Receipt{}, err
	}
	m.state = next
	return storage.Receipt{GameID: next.GameID, CommandID: cmd.ID, Revision: next.Revision}, nil
}

// Advance is driven by a clock owner. It persists the remaining time at most every two seconds.
func (m *Service) Advance(ctx context.Context, now time.Time) error {
	m.mu.Lock()
	if m.state.Execution == "RUNNING" && m.state.Phase == "DEAL" && m.state.DealCardVisible && now.UnixMilli() >= m.state.DealCardDeadlineMS {
		id := m.state.GameID
		actor := m.state.DealSeat
		m.mu.Unlock()
		commandID, err := randomID()
		if err != nil {
			return err
		}
		_, err = m.Dispatch(ctx, game.Command{ID: commandID, GameID: id, Kind: "tick", Actor: actor}, now)
		return err
	}
	w := m.state.Current()
	if m.state.Execution != "RUNNING" || w == nil || w.Status != "active" {
		m.mu.Unlock()
		return nil
	}
	kind := "checkpoint"
	if now.UnixMilli() >= w.DeadlineMS {
		kind = "tick"
	} else if !m.lastCheckpoint.IsZero() && now.Sub(m.lastCheckpoint) < 2*time.Second {
		m.mu.Unlock()
		return nil
	}
	id := m.state.GameID
	windowID := w.ID
	m.mu.Unlock()
	commandID, err := randomID()
	if err != nil {
		return err
	}
	_, err = m.Dispatch(ctx, game.Command{ID: commandID, GameID: id, Kind: kind, WindowID: windowID}, now)
	if err == nil {
		m.mu.Lock()
		m.lastCheckpoint = now
		m.mu.Unlock()
	}
	return err
}
