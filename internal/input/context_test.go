package input

import (
	"context"
	"testing"
	"time"
)

func contextRegistry(t *testing.T) (*Registry, context.Context, time.Time) {
	t.Helper()
	p := Profile{ID: "test", Descriptor: "test", Mode: "four", Mapping: map[string]string{
		"r1:u1": "CONFIRM", "r2:u1": "NEXT", "r1:u2": "PREV", "r1:u3": "CANCEL",
	}}
	r := NewRegistry(map[string]Profile{p.ID: p}, nil)
	ctx := context.Background()
	before := time.Now().Add(-time.Second)
	r.apply(ctx, Event{Kind: "connected", Device: Device{ConnectionID: "one", Descriptor: p.Descriptor, Supported: true}, At: before})
	// The source has actually observed both button reports released.
	report(r, ctx, before, 1)
	report(r, ctx, before, 2)
	r.tick(ctx, before.Add(150*time.Millisecond))
	return r, ctx, before
}

func report(r *Registry, ctx context.Context, at time.Time, id byte, channels ...string) {
	r.apply(ctx, Event{Kind: "report", ConnectionID: "one", ReportID: id, Pressed: channels, At: at})
}

func TestGameContextRejectsBackloggedReportsAndRetainsReleaseState(t *testing.T) {
	r, ctx, before := contextRegistry(t)
	current := r.ResetGameContext()
	after := time.Now()
	// A timer may run before reports already captured by the source are delivered.
	r.tick(ctx, after.Add(150*time.Millisecond))
	report(r, ctx, before.Add(200*time.Millisecond), 1, "r1:u1")
	r.tick(ctx, after.Add(160*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("old press became a command in context %d: %+v", current, edges)
	}
	if got := r.tracker.CurrentPressed("one"); len(got) != 1 || got[0] != "r1:u1" {
		t.Fatalf("old report must still update the held state: %v", got)
	}
	// A different Report ID cannot release the old held button.
	report(r, ctx, after.Add(170*time.Millisecond), 2)
	report(r, ctx, after.Add(180*time.Millisecond), 1, "r1:u1")
	r.tick(ctx, after.Add(250*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("held old press was reinterpreted: %+v", edges)
	}
	report(r, ctx, after.Add(260*time.Millisecond), 1)
	r.tick(ctx, after.Add(360*time.Millisecond))
	report(r, ctx, after.Add(370*time.Millisecond), 1, "r1:u1")
	r.tick(ctx, after.Add(400*time.Millisecond))
	edges := r.Snapshot().Edges
	if len(edges) != 1 || edges[0].ContextID != current || edges[0].Action != "CONFIRM" {
		t.Fatalf("fresh press after release missing or duplicated: %+v", edges)
	}
}

func TestGameContextOldReleaseDoesNotBypassCaptureTimeBarrier(t *testing.T) {
	r, ctx, before := contextRegistry(t)
	report(r, ctx, before.Add(200*time.Millisecond), 1, "r1:u1")
	r.ResetGameContext()
	after := time.Now()
	// This queued release is useful state, but neutral time cannot precede reset.
	report(r, ctx, before.Add(250*time.Millisecond), 1)
	r.tick(ctx, after.Add(150*time.Millisecond))
	// Captured before the 100 ms barrier, even though processed after a later tick.
	report(r, ctx, after.Add(50*time.Millisecond), 1, "r1:u1")
	r.tick(ctx, after.Add(180*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("late delivery bypassed the neutral barrier: %+v", edges)
	}
	report(r, ctx, after.Add(200*time.Millisecond), 1)
	r.tick(ctx, after.Add(300*time.Millisecond))
	report(r, ctx, after.Add(310*time.Millisecond), 1, "r1:u1")
	r.tick(ctx, after.Add(340*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 1 {
		t.Fatalf("fresh press after a complete barrier missing: %+v", edges)
	}
}

func TestGameContextAppliesToConnectionStillQueuedAtReset(t *testing.T) {
	r := NewRegistry(nil, nil)
	ctx := context.Background()
	before := time.Now().Add(-time.Second)
	r.ResetGameContext()
	after := time.Now()
	r.apply(ctx, Event{Kind: "connected", Device: Device{ConnectionID: "one", Descriptor: "test", Supported: true}, At: before})
	r.tick(ctx, after.Add(150*time.Millisecond))
	report(r, ctx, before.Add(200*time.Millisecond), 1, "r1:u1")
	r.tick(ctx, after.Add(160*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("queued connection escaped the context boundary: %+v", edges)
	}
}

func TestGameContextDiscardsPendingDebounceAcrossRepeatedResets(t *testing.T) {
	r, ctx, before := contextRegistry(t)
	report(r, ctx, before.Add(200*time.Millisecond), 1, "r1:u1")
	r.ResetGameContext()
	r.ResetGameContext()
	after := time.Now()
	r.tick(ctx, after.Add(150*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("pending debounce crossed reset: %+v", edges)
	}
	report(r, ctx, before.Add(250*time.Millisecond), 1)
	report(r, ctx, before.Add(260*time.Millisecond), 2, "r2:u1")
	r.tick(ctx, after.Add(250*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("old reports crossed repeated resets: %+v", edges)
	}
}

func TestGameContextQueuedReleaseAllowsFreshPressAfterBarrier(t *testing.T) {
	r, ctx, before := contextRegistry(t)
	report(r, ctx, before.Add(200*time.Millisecond), 1, "r1:u1")
	current := r.ResetGameContext()
	after := time.Now()
	report(r, ctx, before.Add(250*time.Millisecond), 1)
	// A source may deliver both reports before the next normalizer tick.
	report(r, ctx, after.Add(120*time.Millisecond), 2, "r2:u1")
	r.tick(ctx, after.Add(150*time.Millisecond))
	edges := r.Snapshot().Edges
	if len(edges) != 1 || edges[0].ContextID != current || edges[0].Action != "NEXT" {
		t.Fatalf("queued release must permit a genuinely fresh press: %+v", edges)
	}
}

type contextTestSource struct{ events chan Event }

func (s *contextTestSource) Events() <-chan Event { return s.events }
func (s *contextTestSource) Errors() <-chan error { return nil }
func (s *contextTestSource) Close() error         { return nil }

func waitContextState(t *testing.T, r *Registry, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		r.mu.Lock()
		ready := condition()
		r.mu.Unlock()
		if ready {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("input state did not settle")
}

func TestGameContextRejectsDelayedSourceQueueDuringRun(t *testing.T) {
	r, _, _ := contextRegistry(t)
	source := &contextTestSource{events: make(chan Event, 4)}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx, source) }()
	t.Cleanup(func() { cancel(); <-done })
	edges := r.GameEvents()
	// The adapter captured and queued the event before the game transition,
	// but its delivery to Registry.Run is delayed until the new context is armed.
	backlog := make(chan Event, 1)
	backlog <- Event{Kind: "report", ConnectionID: "one", ReportID: 1, Pressed: []string{"r1:u1"}, At: time.Now()}
	current := r.ResetGameContext()
	waitContextState(t, r, func() bool { return !r.tracker.devices["one"].armedAt.IsZero() })
	source.events <- <-backlog
	waitContextState(t, r, func() bool {
		return len(r.devices["one"].LastRaw) == 1 && len(r.tracker.devices["one"].pending) == 0
	})
	select {
	case edge := <-edges:
		t.Fatalf("source backlog produced a new-context command: %+v", edge)
	default:
	}
	source.events <- Event{Kind: "report", ConnectionID: "one", ReportID: 1, At: time.Now()}
	waitContextState(t, r, func() bool { return !r.tracker.devices["one"].armedAt.IsZero() })
	source.events <- Event{Kind: "report", ConnectionID: "one", ReportID: 1, Pressed: []string{"r1:u1"}, At: time.Now()}
	select {
	case edge := <-edges:
		if edge.ContextID != current || edge.Action != "CONFIRM" || edge.Sequence != 1 {
			t.Fatalf("wrong fresh command after releasing old input: %+v", edge)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fresh input was not delivered after the release barrier")
	}
}
