package input

import (
	"context"
	"testing"
	"time"
)

func TestConnectionRequiresObservedNeutral(t *testing.T) {
	for _, reset := range []string{"none", "game", "calibration"} {
		t.Run(reset, func(t *testing.T) {
			r := NewRegistry(nil, nil)
			ctx := context.Background()
			start := time.Now()
			r.apply(ctx, Event{Kind: "connected", Device: Device{ConnectionID: "one", Supported: true}, At: start})
			switch reset {
			case "game":
				r.ResetGameContext()
			case "calibration":
				if err := r.StartCalibration("one", "four", 5); err != nil {
					t.Fatal(err)
				}
			}
			start = time.Now()
			r.tick(ctx, start.Add(150*time.Millisecond))
			report(r, ctx, start.Add(160*time.Millisecond), 0, "B4")
			r.tick(ctx, start.Add(200*time.Millisecond))
			snapshot := r.Snapshot()
			if len(snapshot.Edges) != 0 || (snapshot.Calibration != nil && snapshot.Calibration.Done != 0) {
				t.Fatalf("held button accepted without an observed release: %+v", snapshot)
			}
			report(r, ctx, start.Add(210*time.Millisecond), 0)
			// An early press cancels the neutral interval even if its debounce
			// would have completed after the release barrier.
			report(r, ctx, start.Add(309*time.Millisecond), 0, "B4")
			r.tick(ctx, start.Add(350*time.Millisecond))
			snapshot = r.Snapshot()
			if len(snapshot.Edges) != 0 || (snapshot.Calibration != nil && snapshot.Calibration.Done != 0) {
				t.Fatalf("press bypassed the full release barrier: %+v", snapshot)
			}
			report(r, ctx, start.Add(360*time.Millisecond), 0)
			report(r, ctx, start.Add(460*time.Millisecond), 0, "B4")
			r.tick(ctx, start.Add(490*time.Millisecond))
			snapshot = r.Snapshot()
			if reset == "calibration" {
				if snapshot.Calibration == nil || snapshot.Calibration.Done != 1 {
					t.Fatalf("fresh calibration press missing: %+v", snapshot)
				}
			} else if len(snapshot.Edges) != 1 || snapshot.Edges[0].Sequence != 1 {
				t.Fatalf("fresh press missing or rejected press consumed sequence: %+v", snapshot.Edges)
			}
		})
	}
}

func TestConnectionNeutralIsNotAssumedForAnotherReportID(t *testing.T) {
	r := NewRegistry(nil, nil)
	ctx := context.Background()
	start := time.Unix(100, 0)
	r.apply(ctx, Event{Kind: "connected", Device: Device{ConnectionID: "one", Supported: true}, At: start})
	report(r, ctx, start, 1)
	r.tick(ctx, start.Add(150*time.Millisecond))
	report(r, ctx, start.Add(160*time.Millisecond), 2, "r2:u4")
	r.tick(ctx, start.Add(200*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("another report's neutral armed an initially held button: %+v", edges)
	}
	report(r, ctx, start.Add(210*time.Millisecond), 1)
	r.tick(ctx, start.Add(400*time.Millisecond))
	report(r, ctx, start.Add(410*time.Millisecond), 2, "r2:u4")
	r.tick(ctx, start.Add(450*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 0 {
		t.Fatalf("unrelated report released a held button: %+v", edges)
	}
	report(r, ctx, start.Add(460*time.Millisecond), 2)
	report(r, ctx, start.Add(560*time.Millisecond), 2, "r2:u4")
	r.tick(ctx, start.Add(590*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 1 || edges[0].Channel != "r2:u4" || edges[0].Sequence != 1 {
		t.Fatalf("fresh press after actual release missing: %+v", edges)
	}
	// Reconnecting cannot inherit the observed neutral or sequence.
	r.apply(ctx, Event{Kind: "disconnected", ConnectionID: "one", At: start.Add(600 * time.Millisecond)})
	r.apply(ctx, Event{Kind: "connected", Device: Device{ConnectionID: "one", Supported: true}, At: start.Add(610 * time.Millisecond)})
	r.tick(ctx, start.Add(800*time.Millisecond))
	report(r, ctx, start.Add(810*time.Millisecond), 2, "r2:u4")
	r.tick(ctx, start.Add(850*time.Millisecond))
	if edges := r.Snapshot().Edges; len(edges) != 1 {
		t.Fatalf("reconnect accepted a held button: %+v", edges)
	}
}
