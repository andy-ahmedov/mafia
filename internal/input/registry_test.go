package input_test

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
)

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("condition not reached")
}

func TestFifteenSimulatedConnectionsStaySeparate(t *testing.T) {
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	registry := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go registry.Run(ctx, source)
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	snap := registry.Snapshot()
	for _, d := range snap.Devices {
		if d.Descriptor != "sim:gamepad" || d.ConnectionID == "" {
			t.Fatalf("device: %+v", d)
		}
	}
	time.Sleep(120 * time.Millisecond)
	var wg sync.WaitGroup
	for i := 1; i <= 15; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			if err := source.Set(index, "B4", true); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	waitFor(t, func() bool { return len(registry.Snapshot().Edges) >= 15 })
	edges := registry.Snapshot().Edges
	seen := map[string]bool{}
	for _, e := range edges {
		if e.Action != "CONFIRM" {
			t.Fatalf("wrong action: %+v", e)
		}
		if seen[e.ConnectionID] {
			t.Fatalf("duplicate device: %+v", e)
		}
		seen[e.ConnectionID] = true
	}
	if len(seen) != 15 {
		t.Fatalf("got %d independent sources", len(seen))
	}
}

func TestCalibrationSavesFourDistinctChannels(t *testing.T) {
	var saved input.Profile
	registry := input.NewRegistry(nil, func(_ context.Context, p input.Profile) error { saved = p; return nil })
	source := simulated.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go registry.Run(ctx, source)
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	if err := registry.StartCalibration("sim-01", "four", 0); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 4; i++ {
		time.Sleep(115 * time.Millisecond)
		if err := source.Set(1, "B"+string(rune('0'+i)), true); err != nil {
			t.Fatal(err)
		}
		want := i
		waitFor(t, func() bool { c := registry.Snapshot().Calibration; return c == nil || c.Done >= want })
		if err := source.Set(1, "B"+string(rune('0'+i)), false); err != nil {
			t.Fatal(err)
		}
	}
	if saved.ID != "sim:gamepad" || saved.Mapping["B4"] != "CONFIRM" {
		t.Fatalf("saved profile: %+v", saved)
	}
}

func TestUnassignedChannelDoesNotBlockMappedButton(t *testing.T) {
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	registry := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go registry.Run(ctx, source)
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	time.Sleep(120 * time.Millisecond)
	if err := source.Set(1, "B5", true); err != nil {
		t.Fatal(err)
	}
	if err := source.Set(1, "B1", true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(registry.Snapshot().Edges) > 0 })
	snap := registry.Snapshot()
	if snap.Edges[0].Action != "PREV" {
		t.Fatalf("mapped action blocked: %+v", snap.Edges)
	}
	if !reflect.DeepEqual(snap.Devices[0].LastRaw, []string{"B1", "B5"}) {
		t.Fatalf("raw diagnostics lost channels: %v", snap.Devices[0].LastRaw)
	}
}

func TestGameContextBlocksHeldButtonUntilRelease(t *testing.T) {
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	registry := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go registry.Run(ctx, source)
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	edges := registry.GameEvents()
	firstContext := registry.ResetGameContext()
	time.Sleep(150 * time.Millisecond)
	if err := source.Set(1, "B4", true); err != nil {
		t.Fatal(err)
	}
	var first input.Edge
	select {
	case first = <-edges:
	case <-time.After(time.Second):
		t.Fatal("first press was not delivered")
	}
	if first.ContextID != firstContext || first.Action != "CONFIRM" || first.ConnectionID != "sim-01" {
		t.Fatalf("wrong first game edge: %+v", first)
	}
	secondContext := registry.ResetGameContext()
	select {
	case edge := <-edges:
		t.Fatalf("held button crossed game context: %+v", edge)
	case <-time.After(150 * time.Millisecond):
	}
	if err := source.Set(1, "B4", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(150 * time.Millisecond)
	if err := source.Set(1, "B4", true); err != nil {
		t.Fatal(err)
	}
	select {
	case edge := <-edges:
		if edge.ContextID != secondContext || edge.Action != "CONFIRM" || edge.Sequence <= first.Sequence {
			t.Fatalf("wrong edge after release: %+v", edge)
		}
	case <-time.After(time.Second):
		t.Fatal("new press after release was not delivered")
	}
}
