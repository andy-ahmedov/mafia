package httpapi

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
	"github.com/andy-ahmedov/mafia/internal/match"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestCalibrationRetryUnblocksTestGameStart(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := storage.Open(filepath.Join(t.TempDir(), "calibration.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	attempts := 0
	registry := input.NewRegistry(nil, func(ctx context.Context, p input.Profile) error {
		attempts++
		if attempts == 1 {
			return errors.New("temporary write failure")
		}
		return store.SaveProfile(ctx, p)
	})
	source := simulated.New()
	done := make(chan struct{})
	go func() { defer close(done); registry.Run(ctx, source) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	service, err := match.New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	l := &lab{registry: registry, service: service}
	for attempt := 1; attempt <= 2; attempt++ {
		if err := registry.StartCalibration("sim-01", "four", 0); err != nil {
			t.Fatal(err)
		}
		for button := 1; button <= 4; button++ {
			// Exercise the event-driven normalizer's real 100 ms release barrier.
			time.Sleep(120 * time.Millisecond)
			channel := fmt.Sprintf("B%d", button)
			if err := source.Set(1, channel, true); err != nil {
				t.Fatal(err)
			}
			waitFor(t, func() bool {
				cal := registry.Snapshot().Calibration
				return cal == nil || cal.Done >= button
			})
			if err := source.Set(1, channel, false); err != nil {
				t.Fatal(err)
			}
		}
		if attempt == 1 {
			if fault := registry.Snapshot().Fault; !strings.Contains(fault, "temporary write failure") {
				t.Fatalf("failed calibration did not expose the save fault: %q", fault)
			}
			if err := l.start(ctx, config.Default(), "blocked-start"); err == nil || service.Snapshot().GameID != "" {
				t.Fatal("test game started despite unresolved calibration failure")
			}
		}
	}
	profiles, err := store.ListProfiles(ctx)
	if err != nil || profiles["sim:gamepad"].Mapping["B4"] != "CONFIRM" {
		t.Fatalf("retry did not persist a usable profile: %+v %v", profiles, err)
	}
	if err := l.start(ctx, config.Default(), "recovered-start"); err != nil {
		t.Fatalf("successful calibration retry still blocks test game: %v", err)
	}
	if state := service.Snapshot(); state.GameID == "" || state.Phase != "DEAL" {
		t.Fatalf("test game did not start after calibration recovery: %+v", state)
	}
}
