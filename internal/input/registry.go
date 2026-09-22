package input

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"
)

type DeviceView struct {
	Device
	ProfileID string   `json:"profileId,omitempty"`
	LastRaw   []string `json:"lastRaw"`
}
type CalibrationView struct {
	ConnectionID string `json:"connectionId"`
	Mode         string `json:"mode"`
	NextAction   string `json:"nextAction"`
	Done         int    `json:"done"`
	Total        int    `json:"total"`
	Message      string `json:"message,omitempty"`
}
type Snapshot struct {
	Devices     []DeviceView     `json:"devices"`
	Edges       []Edge           `json:"edges"`
	Calibration *CalibrationView `json:"calibration,omitempty"`
	Fault       string           `json:"fault,omitempty"`
	Revision    uint64           `json:"revision"`
}
type calibration struct {
	connection string
	mode       string
	actions    []string
	mapping    map[string]string
	index      int
}
type Registry struct {
	mu            sync.Mutex
	devices       map[string]DeviceView
	rawReports    map[string]map[byte][]string
	profiles      map[string]Profile
	tracker       *Tracker
	cal           *calibration
	edges         []Edge
	fault         string // Source and queue failures survive successful calibration.
	profileFaults map[string]string
	calMessage    string
	revision      uint64
	contextID     uint64
	contextSince  time.Time
	gameEvents    chan Edge
	saveProfile   func(context.Context, Profile) error
}

func NewRegistry(profiles map[string]Profile, save func(context.Context, Profile) error) *Registry {
	copyProfiles := map[string]Profile{}
	for k, v := range profiles {
		copyProfiles[k] = v
	}
	return &Registry{devices: map[string]DeviceView{}, rawReports: map[string]map[byte][]string{}, profiles: copyProfiles, profileFaults: map[string]string{}, tracker: NewTracker(30*time.Millisecond, 100*time.Millisecond), saveProfile: save}
}
func (r *Registry) Snapshot() Snapshot {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := Snapshot{Fault: r.fault, Revision: r.revision, Edges: append([]Edge{}, r.edges...), Devices: []DeviceView{}}
	if s.Fault == "" && len(r.profileFaults) > 0 {
		descriptors := make([]string, 0, len(r.profileFaults))
		for descriptor := range r.profileFaults {
			descriptors = append(descriptors, descriptor)
		}
		sort.Strings(descriptors)
		s.Fault = r.profileFaults[descriptors[0]]
	}
	for _, d := range r.devices {
		d.LastRaw = append([]string{}, d.LastRaw...)
		s.Devices = append(s.Devices, d)
	}
	sort.Slice(s.Devices, func(i, j int) bool { return s.Devices[i].ConnectionID < s.Devices[j].ConnectionID })
	if r.cal != nil {
		c := r.cal
		s.Calibration = &CalibrationView{c.connection, c.mode, c.actions[c.index], c.index, len(c.actions), r.calMessage}
	}
	return s
}
func (r *Registry) Profiles() map[string]Profile {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := map[string]Profile{}
	for k, p := range r.profiles {
		result[k] = p
	}
	return result
}

// GameEvents delivers normalized edges to one trusted game router. The browser
// never supplies actor IDs; the router resolves them from connection IDs.
func (r *Registry) GameEvents() <-chan Edge {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gameEvents == nil {
		r.gameEvents = make(chan Edge, 256)
	}
	return r.gameEvents
}

func (r *Registry) ResetGameContext() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.contextID++
	r.contextSince = time.Now()
	for id := range r.devices {
		r.tracker.resetContextAt(id, r.contextSince)
	}
	return r.contextID
}

func (r *Registry) GameContext() uint64 { r.mu.Lock(); defer r.mu.Unlock(); return r.contextID }
func (r *Registry) StartCalibration(id, mode string, count int) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.devices[id]
	if !ok {
		return errors.New("устройство не найдено")
	}
	if !d.Supported {
		return errors.New("устройство не поддерживается")
	}
	actions := CalibrationActions(mode, count)
	if len(actions) == 0 {
		return errors.New("неизвестный профиль")
	}
	r.cal = &calibration{connection: id, mode: mode, actions: actions, mapping: map[string]string{}}
	r.calMessage = ""
	r.tracker.ResetContext(id)
	r.revision++
	return nil
}
func (r *Registry) CancelCalibration() {
	r.mu.Lock()
	r.cal = nil
	r.calMessage = ""
	r.revision++
	r.mu.Unlock()
}

func (r *Registry) Run(ctx context.Context, source Source) {
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	defer source.Close()
	events := source.Events()
	errorsCh := source.Errors()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-events:
			if !ok {
				if ctx.Err() == nil {
					r.setFault("источник ввода остановлен")
				}
				return
			}
			r.apply(ctx, e)
		case err, ok := <-errorsCh:
			if !ok {
				errorsCh = nil
				continue
			}
			if ok && err != nil {
				r.setFault(err.Error())
				return
			}
		case now := <-tick.C:
			r.tick(ctx, now)
		}
	}
}
func (r *Registry) setFault(message string) {
	r.mu.Lock()
	r.fault = message
	r.revision++
	r.mu.Unlock()
}
func (r *Registry) apply(ctx context.Context, e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e.At.IsZero() {
		e.At = time.Now()
	}
	switch e.Kind {
	case "connected":
		d := DeviceView{Device: e.Device, LastRaw: []string{}}
		if p, ok := r.profiles[e.Device.Descriptor]; ok {
			d.ProfileID = p.ID
		}
		r.devices[e.Device.ConnectionID] = d
		r.rawReports[e.Device.ConnectionID] = map[byte][]string{}
		r.tracker.Add(e.Device.ConnectionID)
		if !r.contextSince.IsZero() {
			// The connection itself may still have been queued during reset.
			boundary := r.contextSince
			if e.At.After(boundary) {
				boundary = e.At
			}
			r.tracker.resetContextAt(e.Device.ConnectionID, boundary)
		}
	case "disconnected":
		delete(r.devices, e.ConnectionID)
		delete(r.rawReports, e.ConnectionID)
		r.tracker.Remove(e.ConnectionID)
		if r.cal != nil && r.cal.connection == e.ConnectionID {
			r.cal = nil
		}
	case "report":
		d, ok := r.devices[e.ConnectionID]
		if !ok || !d.Supported {
			return
		}
		r.rawReports[e.ConnectionID][e.ReportID] = append([]string(nil), e.Pressed...)
		all := map[string]bool{}
		for _, channels := range r.rawReports[e.ConnectionID] {
			for _, channel := range channels {
				all[channel] = true
			}
		}
		d.LastRaw = make([]string, 0, len(all))
		for channel := range all {
			d.LastRaw = append(d.LastRaw, channel)
		}
		sort.Strings(d.LastRaw)
		filtered := e.Pressed
		if r.cal == nil || r.cal.connection != e.ConnectionID {
			if p, ok := r.profiles[d.Descriptor]; ok {
				filtered = nil
				for _, channel := range e.Pressed {
					if _, mapped := p.Mapping[channel]; mapped {
						filtered = append(filtered, channel)
					}
				}
			}
		}
		r.tracker.Apply(e.ConnectionID, e.ReportID, filtered, e.At)
		r.devices[e.ConnectionID] = d
	default:
		return
	}
	r.revision++
}
func (r *Registry) tick(ctx context.Context, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, d := range r.devices {
		for _, edge := range r.tracker.Tick(id, now) {
			if r.cal != nil && r.cal.connection == id {
				used := false
				for channel := range r.cal.mapping {
					if channel == edge.Channel {
						used = true
						break
					}
				}
				if used {
					r.calMessage = "Этот канал уже назначен; нажмите другую кнопку."
					r.revision++
					continue
				}
				r.calMessage = ""
				r.cal.mapping[edge.Channel] = r.cal.actions[r.cal.index]
				r.cal.index++
				if r.cal.index == len(r.cal.actions) {
					p := Profile{ID: d.Descriptor, Descriptor: d.Descriptor, Mode: r.cal.mode, Mapping: r.cal.mapping}
					if err := p.Validate(); err != nil {
						r.profileFaults[p.ID] = err.Error()
					} else if r.saveProfile != nil {
						if err := r.saveProfile(ctx, p); err != nil {
							r.profileFaults[p.ID] = fmt.Sprintf("профиль не сохранён: %v", err)
						} else {
							delete(r.profileFaults, p.ID)
							r.profiles[p.ID] = p
							r.applyProfile(p.ID)
						}
					} else {
						delete(r.profileFaults, p.ID)
						r.profiles[p.ID] = p
						r.applyProfile(p.ID)
					}
					r.cal = nil
				} else {
					r.tracker.ResetContext(id)
				}
				r.revision++
				continue
			}
			if p, ok := r.profiles[d.Descriptor]; ok {
				edge.Action = p.Mapping[edge.Channel]
			}
			edge.ContextID = r.contextID
			if r.gameEvents != nil && edge.Action != "" {
				select {
				case r.gameEvents <- edge:
				default:
					r.fault = "переполнена очередь игровых нажатий"
				}
			}
			r.edges = append(r.edges, edge)
			if len(r.edges) > 40 {
				r.edges = r.edges[len(r.edges)-40:]
			}
			r.revision++
		}
	}
}
func (r *Registry) applyProfile(id string) {
	for key, d := range r.devices {
		if d.Descriptor == id {
			d.ProfileID = id
			r.devices[key] = d
			r.tracker.ResetContext(key)
		}
	}
}
