package simulated

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/andy-ahmedov/mafia/internal/input"
)

// Source models distinct connections with the same descriptor. It never runs in
// production unless the process was explicitly started with --input=simulated.
type Source struct {
	mu      sync.Mutex
	events  chan input.Event
	errors  chan error
	pressed [15]map[string]bool
	closed  bool
}

func New() *Source {
	s := &Source{events: make(chan input.Event, 1024), errors: make(chan error, 1)}
	for i := 0; i < 15; i++ {
		s.pressed[i] = map[string]bool{}
		id := fmt.Sprintf("sim-%02d", i+1)
		s.events <- input.Event{Kind: "connected", Device: input.Device{ConnectionID: id, Descriptor: "sim:gamepad", Label: fmt.Sprintf("Виртуальный пульт P%02d", i+1), VendorID: 0x1234, ProductID: 0x5678, UsagePage: 1, Usage: 5, Supported: true}, At: time.Now()}
		// This source owns the initial button state and can report it explicitly.
		s.events <- input.Event{Kind: "report", ConnectionID: id, ReportID: 0, At: time.Now()}
	}
	return s
}
func (s *Source) Events() <-chan input.Event { return s.events }
func (s *Source) Errors() <-chan error       { return s.errors }
func (s *Source) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed {
		s.closed = true
		close(s.events)
		close(s.errors)
	}
	return nil
}
func (s *Source) Set(index int, channel string, down bool) error {
	if index < 1 || index > 15 {
		return errors.New("номер пульта должен быть 1…15")
	}
	valid := false
	for i := 1; i <= 17; i++ {
		if channel == fmt.Sprintf("B%d", i) {
			valid = true
			break
		}
	}
	if !valid {
		return errors.New("канал должен быть B1…B17")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("симулятор остановлен")
	}
	buttons := s.pressed[index-1]
	if down {
		buttons[channel] = true
	} else {
		delete(buttons, channel)
	}
	pressed := make([]string, 0, len(buttons))
	for k := range buttons {
		pressed = append(pressed, k)
	}
	select {
	case s.events <- input.Event{Kind: "report", ConnectionID: fmt.Sprintf("sim-%02d", index), ReportID: 0, Pressed: pressed, At: time.Now()}:
		return nil
	default:
		select {
		case s.errors <- errors.New("переполнена очередь симулятора"):
		default:
		}
		return errors.New("очередь ввода переполнена")
	}
}
