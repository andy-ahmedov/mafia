package input

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

type Device struct {
	ConnectionID string `json:"connectionId"`
	Descriptor   string `json:"descriptor"`
	Label        string `json:"label"`
	VendorID     uint16 `json:"vendorId"`
	ProductID    uint16 `json:"productId"`
	UsagePage    uint16 `json:"usagePage"`
	Usage        uint16 `json:"usage"`
	Supported    bool   `json:"supported"`
	Reason       string `json:"reason,omitempty"`
}
type Event struct {
	Kind         string
	Device       Device
	ConnectionID string
	ReportID     byte
	Pressed      []string  // complete set for this report ID; other IDs retain their state
	At           time.Time // captured with time.Now before enqueueing; retain its monotonic clock
}
type Source interface {
	Events() <-chan Event
	Errors() <-chan error
	Close() error
}

type Profile struct {
	ID         string            `json:"id"`
	Descriptor string            `json:"descriptor"`
	Mode       string            `json:"mode"`
	Mapping    map[string]string `json:"mapping"` // physical channel -> semantic action
}

func (p Profile) Validate() error {
	if p.ID == "" || len(p.ID) > 80 || strings.TrimSpace(p.ID) != p.ID {
		return errors.New("неверный ID профиля")
	}
	if p.Descriptor == "" || len(p.Descriptor) > 100 {
		return errors.New("неверный тип устройства")
	}
	if p.ID != p.Descriptor {
		return errors.New("ID профиля должен соответствовать типу устройства")
	}
	if p.Mode != "four" && p.Mode != "numbers" {
		return errors.New("неверный режим профиля")
	}
	seen := map[string]bool{}
	for channel, action := range p.Mapping {
		if channel == "" || len(channel) > 40 {
			return errors.New("неверный канал")
		}
		if seen[action] {
			return fmt.Errorf("действие %s назначено дважды", action)
		}
		seen[action] = true
		if action != "PREV" && action != "NEXT" && action != "CONFIRM" && action != "CANCEL" && !seatAction(action) {
			return fmt.Errorf("неизвестное действие %s", action)
		}
		if p.Mode == "four" && seatAction(action) {
			return errors.New("номерная кнопка в четырёхкнопочном профиле")
		}
		if p.Mode == "numbers" && (action == "PREV" || action == "NEXT") {
			return errors.New("стрелка в номерном профиле")
		}
	}
	for _, required := range []string{"CONFIRM", "CANCEL"} {
		if !seen[required] {
			return fmt.Errorf("нет действия %s", required)
		}
	}
	if p.Mode == "four" {
		for _, a := range []string{"PREV", "NEXT"} {
			if !seen[a] {
				return fmt.Errorf("нет действия %s", a)
			}
		}
	}
	if p.Mode == "numbers" {
		maxSeat := 0
		for i := 1; i <= 15; i++ {
			if seen[fmt.Sprintf("SEAT_%d", i)] {
				maxSeat = i
			}
		}
		if maxSeat < 5 {
			return errors.New("нужны номерные кнопки как минимум для пяти мест")
		}
		for i := 1; i <= maxSeat; i++ {
			if !seen[fmt.Sprintf("SEAT_%d", i)] {
				return fmt.Errorf("нет кнопки места %d", i)
			}
		}
		if len(seen) != maxSeat+2 {
			return errors.New("неверный набор номерных кнопок")
		}
	}
	return nil
}
func seatAction(a string) bool {
	for i := 1; i <= 15; i++ {
		if a == fmt.Sprintf("SEAT_%d", i) {
			return true
		}
	}
	return false
}
func CalibrationActions(mode string, count int) []string {
	if mode == "four" {
		return []string{"PREV", "NEXT", "CANCEL", "CONFIRM"}
	}
	if mode == "numbers" {
		if count < 5 || count > 15 {
			return nil
		}
		result := make([]string, 0, count+2)
		for i := 1; i <= count; i++ {
			result = append(result, fmt.Sprintf("SEAT_%d", i))
		}
		return append(result, "CANCEL", "CONFIRM")
	}
	return nil
}

type Edge struct {
	ConnectionID string    `json:"connectionId"`
	Channel      string    `json:"channel"`
	Action       string    `json:"action,omitempty"`
	Sequence     uint64    `json:"sequence"`
	ContextID    uint64    `json:"contextId"`
	At           time.Time `json:"at"`
}
type pending struct {
	due    time.Time
	active bool
}
type reportState struct{ pressed map[string]bool }
type deviceState struct {
	reports      map[byte]*reportState
	stable       map[string]bool
	pending      map[string]pending
	releases     map[string]time.Time
	neutralSince time.Time
	armedAt      time.Time
	contextSince time.Time
	sequence     uint64
	blocked      bool
}

// Tracker is called from one event loop. Report state is isolated per connection and report ID.
type Tracker struct {
	devices  map[string]*deviceState
	debounce time.Duration
	barrier  time.Duration
}

func NewTracker(debounce, barrier time.Duration) *Tracker {
	return &Tracker{devices: map[string]*deviceState{}, debounce: debounce, barrier: barrier}
}
func (t *Tracker) Add(id string) {
	t.devices[id] = &deviceState{reports: map[byte]*reportState{}, stable: map[string]bool{}, pending: map[string]pending{}, releases: map[string]time.Time{}}
}
func (t *Tracker) Remove(id string) { delete(t.devices, id) }
func (t *Tracker) CurrentPressed(id string) []string {
	d := t.devices[id]
	if d == nil {
		return nil
	}
	set := map[string]bool{}
	for _, report := range d.reports {
		for channel := range report.pressed {
			set[channel] = true
		}
	}
	result := make([]string, 0, len(set))
	for channel := range set {
		result = append(result, channel)
	}
	sort.Strings(result)
	return result
}
func (t *Tracker) ResetContext(id string) {
	t.resetContextAt(id, time.Now())
}
func (t *Tracker) resetContextAt(id string, now time.Time) {
	if d := t.devices[id]; d != nil {
		d.pending = map[string]pending{}
		d.neutralSince = time.Time{}
		d.armedAt = time.Time{}
		d.contextSince = now
		d.blocked = true
		// No report yet means unknown state, not released buttons.
		neutral := len(d.reports) > 0
		for _, report := range d.reports {
			if len(report.pressed) > 0 {
				neutral = false
				break
			}
		}
		if neutral {
			d.neutralSince = now
			d.blocked = false
		}
	}
}
func (t *Tracker) Apply(id string, reportID byte, pressed []string, now time.Time) {
	d := t.devices[id]
	if d == nil {
		return
	}
	if _, observed := d.reports[reportID]; !observed && len(pressed) > 0 {
		// A neutral report from another ID cannot prove that this button was
		// released after connection. Require a real release before accepting it.
		d.pending = map[string]pending{}
		d.neutralSince = time.Time{}
		d.armedAt = time.Time{}
		d.blocked = true
	}
	// Readiness belongs to capture time, not the later delivery/tick time. A
	// queued press that preceded the release barrier must not become actionable.
	d.arm(now, t.barrier)
	// A stable release can finish between reports without requiring a timer tick.
	d.settleReleases(now)
	set := map[string]bool{}
	for _, c := range pressed {
		set[c] = true
	}
	d.reports[reportID] = &reportState{pressed: set}
	current := map[string]bool{}
	for _, r := range d.reports {
		for c := range r.pressed {
			current[c] = true
		}
	}
	if len(current) == 0 {
		if d.neutralSince.IsZero() {
			d.neutralSince = now
			if d.neutralSince.Before(d.contextSince) {
				d.neutralSince = d.contextSince
			}
		}
	} else {
		d.neutralSince = time.Time{}
	}
	for c := range d.pending {
		if !current[c] {
			delete(d.pending, c)
		}
	}
	for c := range d.stable {
		if current[c] {
			delete(d.releases, c)
		} else if _, releasing := d.releases[c]; !releasing {
			d.releases[c] = now.Add(t.debounce)
		}
	}
	if !d.contextSince.IsZero() && !now.After(d.contextSince) {
		// Keep old reports as state observations, including releases and other
		// Report IDs, but invalidate their commands and any previously armed state.
		d.pending = map[string]pending{}
		d.armedAt = time.Time{}
		d.blocked = len(current) != 0
		return
	}
	if len(current) == 0 {
		d.blocked = false
		return
	}
	if d.blocked {
		return
	}
	if d.armedAt.IsZero() || now.Before(d.armedAt) {
		d.armedAt = time.Time{}
		return
	}
	for c := range current {
		if !d.stable[c] {
			if _, ok := d.pending[c]; !ok {
				d.pending[c] = pending{due: now.Add(t.debounce), active: true}
			}
		}
	}
	if len(current) > 1 {
		d.blocked = true
		d.pending = map[string]pending{}
	}
}
func (t *Tracker) Tick(id string, now time.Time) []Edge {
	d := t.devices[id]
	if d == nil {
		return nil
	}
	d.arm(now, t.barrier)
	d.settleReleases(now)
	var channels []string
	for c, p := range d.pending {
		if !now.Before(p.due) {
			channels = append(channels, c)
		}
	}
	sort.Strings(channels)
	var result []Edge
	for _, c := range channels {
		delete(d.pending, c)
		d.stable[c] = true
		d.sequence++
		result = append(result, Edge{ConnectionID: id, Channel: c, Sequence: d.sequence, At: now})
	}
	return result
}

func (d *deviceState) settleReleases(now time.Time) {
	for channel, due := range d.releases {
		if !now.Before(due) {
			delete(d.stable, channel)
			delete(d.releases, channel)
		}
	}
}

func (d *deviceState) arm(now time.Time, barrier time.Duration) {
	if d.armedAt.IsZero() && !d.neutralSince.IsZero() && now.Sub(d.neutralSince) >= barrier {
		d.armedAt = d.neutralSince.Add(barrier)
	}
}

// SplitRawHID checks both dimensions before slicing the report payload.
func SplitRawHID(data []byte, size, count uint32) ([][]byte, error) {
	if size == 0 || count == 0 || uint64(size)*uint64(count) > uint64(len(data)) {
		return nil, errors.New("invalid RAWHID size/count")
	}
	result := make([][]byte, 0, count)
	for i := uint32(0); i < count; i++ {
		start := int(i * size)
		result = append(result, data[start:start+int(size)])
	}
	return result, nil
}
