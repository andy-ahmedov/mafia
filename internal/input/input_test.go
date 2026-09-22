package input

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

func TestTrackerDebounceHoldAndIndependence(t *testing.T) {
	start := time.Unix(100, 0)
	tr := NewTracker(30*time.Millisecond, 100*time.Millisecond)
	for _, id := range []string{"a", "b"} {
		tr.Add(id)
		tr.Apply(id, 0, nil, start)
		tr.Tick(id, start.Add(100*time.Millisecond))
	}
	tr.Apply("a", 0, []string{"B1"}, start.Add(101*time.Millisecond))
	tr.Apply("b", 0, []string{"B2"}, start.Add(101*time.Millisecond))
	if got := tr.Tick("a", start.Add(129*time.Millisecond)); len(got) != 0 {
		t.Fatalf("early edge: %v", got)
	}
	a := tr.Tick("a", start.Add(131*time.Millisecond))
	b := tr.Tick("b", start.Add(131*time.Millisecond))
	if len(a) != 1 || a[0].Channel != "B1" || len(b) != 1 || b[0].Channel != "B2" {
		t.Fatalf("independent edges: %v %v", a, b)
	}
	tr.Apply("a", 0, []string{"B1"}, start.Add(200*time.Millisecond))
	if got := tr.Tick("a", start.Add(time.Second)); len(got) != 0 {
		t.Fatalf("hold repeated: %v", got)
	}
	tr.Apply("a", 0, nil, start.Add(time.Second))
	tr.Apply("a", 0, []string{"B1"}, start.Add(time.Second+time.Millisecond))
	tr.Apply("a", 0, nil, start.Add(time.Second+10*time.Millisecond))
	if got := tr.Tick("a", start.Add(2*time.Second)); len(got) != 0 {
		t.Fatalf("bounce counted: %v", got)
	}
}

func TestTrackerReleaseDebounce(t *testing.T) {
	for _, gap := range []time.Duration{time.Millisecond, 29 * time.Millisecond, 30 * time.Millisecond, 100 * time.Millisecond} {
		for _, tickDuringRelease := range []bool{false, true} {
			t.Run(fmt.Sprintf("gap=%s/tick=%t", gap, tickDuringRelease), func(t *testing.T) {
				start := time.Unix(100, 0)
				tr := NewTracker(30*time.Millisecond, 100*time.Millisecond)
				tr.Add("one")
				tr.Apply("one", 0, nil, start)
				tr.Apply("one", 0, []string{"B1"}, start.Add(100*time.Millisecond))
				if got := tr.Tick("one", start.Add(130*time.Millisecond)); len(got) != 1 || got[0].Sequence != 1 {
					t.Fatalf("initial press missing: %v", got)
				}

				releasedAt := start.Add(200 * time.Millisecond)
				tr.Apply("one", 0, nil, releasedAt)
				if tickDuringRelease {
					// Repeated neutral reports must not restart release debounce.
					tr.Apply("one", 0, nil, releasedAt.Add(gap/2))
					if got := tr.Tick("one", releasedAt.Add(gap)); len(got) != 0 {
						t.Fatalf("release emitted an edge: %v", got)
					}
				}
				tr.Apply("one", 0, []string{"B1"}, releasedAt.Add(gap))
				got := tr.Tick("one", releasedAt.Add(gap+30*time.Millisecond))
				if gap < 30*time.Millisecond {
					if len(got) != 0 {
						t.Fatalf("false release repeated a held press: %v", got)
					}
				} else if len(got) != 1 || got[0].Channel != "B1" || got[0].Sequence != 2 {
					t.Fatalf("stable release did not permit a fresh press: %v", got)
				}

				// A later genuine release must rearm the same channel, with no
				// sequence consumed by any rejected bounce.
				tr.Apply("one", 0, nil, start.Add(time.Second))
				tr.Apply("one", 0, []string{"B1"}, start.Add(time.Second+30*time.Millisecond))
				wantSequence := uint64(3)
				if gap < 30*time.Millisecond {
					wantSequence = 2
				}
				if got := tr.Tick("one", start.Add(time.Second+60*time.Millisecond)); len(got) != 1 || got[0].Sequence != wantSequence {
					t.Fatalf("fresh press has wrong sequence, want %d: %v", wantSequence, got)
				}
			})
		}
	}
}

func TestTrackerReleaseDebounceKeepsChannelsIndependent(t *testing.T) {
	start := time.Unix(100, 0)
	tr := NewTracker(30*time.Millisecond, 100*time.Millisecond)
	for _, id := range []string{"a", "b"} {
		tr.Add(id)
		tr.Apply(id, 1, nil, start)
		tr.Apply(id, 1, []string{"r1:u1"}, start.Add(100*time.Millisecond))
		if got := tr.Tick(id, start.Add(130*time.Millisecond)); len(got) != 1 || got[0].Sequence != 1 {
			t.Fatalf("initial press missing for %s: %v", id, got)
		}
	}
	tr.Apply("a", 1, nil, start.Add(200*time.Millisecond))
	tr.Apply("b", 1, nil, start.Add(200*time.Millisecond))
	tr.Apply("a", 1, []string{"r1:u1"}, start.Add(201*time.Millisecond))
	// A release from another Report ID cannot release the held channel.
	tr.Apply("a", 2, nil, start.Add(202*time.Millisecond))
	tr.Apply("b", 1, []string{"r1:u1"}, start.Add(230*time.Millisecond))
	if got := tr.Tick("a", start.Add(260*time.Millisecond)); len(got) != 0 {
		t.Fatalf("false or unrelated release repeated device a: %v", got)
	}
	if got := tr.Tick("b", start.Add(260*time.Millisecond)); len(got) != 1 || got[0].Sequence != 2 {
		t.Fatalf("device a's hold blocked device b's fresh press: %v", got)
	}

	// Release stability is per channel: a fresh channel may be accepted while
	// the previous channel's release is still being debounced.
	tr.Apply("a", 1, nil, start.Add(300*time.Millisecond))
	tr.Apply("a", 2, []string{"r2:u1"}, start.Add(301*time.Millisecond))
	if got := tr.Tick("a", start.Add(331*time.Millisecond)); len(got) != 1 || got[0].Channel != "r2:u1" || got[0].Sequence != 2 {
		t.Fatalf("release debounce blocked another channel: %v", got)
	}
}

func TestTrackerReleaseDebounceSurvivesContextReset(t *testing.T) {
	start := time.Unix(100, 0)
	tr := NewTracker(30*time.Millisecond, 100*time.Millisecond)
	tr.Add("one")
	tr.Apply("one", 0, nil, start)
	tr.Apply("one", 0, []string{"B1"}, start.Add(100*time.Millisecond))
	if got := tr.Tick("one", start.Add(130*time.Millisecond)); len(got) != 1 {
		t.Fatalf("initial press missing: %v", got)
	}
	tr.Apply("one", 0, nil, start.Add(200*time.Millisecond))
	tr.resetContextAt("one", start.Add(210*time.Millisecond))
	// The release must settle even if a context reset occurred during debounce.
	if got := tr.Tick("one", start.Add(310*time.Millisecond)); len(got) != 0 {
		t.Fatalf("release crossed context as a press: %v", got)
	}
	tr.Apply("one", 0, []string{"B1"}, start.Add(311*time.Millisecond))
	if got := tr.Tick("one", start.Add(341*time.Millisecond)); len(got) != 1 || got[0].Sequence != 2 {
		t.Fatalf("fresh press after context barrier missing: %v", got)
	}

	tr.resetContextAt("one", start.Add(350*time.Millisecond))
	tr.Apply("one", 0, nil, start.Add(360*time.Millisecond))
	tr.Apply("one", 0, []string{"B1"}, start.Add(361*time.Millisecond))
	if got := tr.Tick("one", start.Add(500*time.Millisecond)); len(got) != 0 {
		t.Fatalf("false release bypassed context barrier: %v", got)
	}
	tr.Apply("one", 0, nil, start.Add(600*time.Millisecond))
	tr.Apply("one", 0, []string{"B1"}, start.Add(700*time.Millisecond))
	if got := tr.Tick("one", start.Add(730*time.Millisecond)); len(got) != 1 || got[0].Sequence != 3 {
		t.Fatalf("fresh press after stable neutral missing: %v", got)
	}
}

func TestReportIDAndBarrier(t *testing.T) {
	start := time.Unix(100, 0)
	tr := NewTracker(30*time.Millisecond, 100*time.Millisecond)
	tr.Add("one")
	tr.Apply("one", 1, nil, start)
	tr.Tick("one", start.Add(100*time.Millisecond))
	tr.Apply("one", 1, []string{"r1:u1"}, start.Add(101*time.Millisecond))
	tr.Apply("one", 2, nil, start.Add(102*time.Millisecond)) // unrelated report must not release r1
	if pressed := tr.CurrentPressed("one"); !reflect.DeepEqual(pressed, []string{"r1:u1"}) {
		t.Fatalf("diagnostic state lost: %v", pressed)
	}
	if got := tr.Tick("one", start.Add(132*time.Millisecond)); len(got) != 1 || got[0].Channel != "r1:u1" {
		t.Fatalf("report state lost: %v", got)
	}
	tr.resetContextAt("one", start.Add(135*time.Millisecond))
	tr.Apply("one", 1, []string{"r1:u1"}, start.Add(140*time.Millisecond))
	if got := tr.Tick("one", start.Add(time.Second)); len(got) != 0 {
		t.Fatalf("held key crossed context: %v", got)
	}
	tr.Apply("one", 1, nil, start.Add(time.Second))
	tr.Tick("one", start.Add(time.Second+100*time.Millisecond))
	tr.Apply("one", 1, []string{"r1:u1"}, start.Add(time.Second+101*time.Millisecond))
	if got := tr.Tick("one", start.Add(time.Second+131*time.Millisecond)); len(got) != 1 {
		t.Fatalf("fresh key missing: %v", got)
	}
}
func TestSimultaneousButtonsAndRawReports(t *testing.T) {
	start := time.Unix(100, 0)
	tr := NewTracker(30*time.Millisecond, 100*time.Millisecond)
	tr.Add("one")
	tr.Apply("one", 0, nil, start)
	tr.Tick("one", start.Add(100*time.Millisecond))
	tr.Apply("one", 0, []string{"B1", "B4"}, start.Add(101*time.Millisecond))
	if got := tr.Tick("one", start.Add(200*time.Millisecond)); len(got) != 0 {
		t.Fatalf("ambiguous combo accepted: %v", got)
	}
	tr.Apply("one", 0, []string{"B4"}, start.Add(201*time.Millisecond))
	if got := tr.Tick("one", start.Add(300*time.Millisecond)); len(got) != 0 {
		t.Fatalf("remaining held key accepted: %v", got)
	}
	reports, err := SplitRawHID([]byte{1, 2, 3, 4, 5, 6}, 3, 2)
	if err != nil || !reflect.DeepEqual(reports, [][]byte{{1, 2, 3}, {4, 5, 6}}) {
		t.Fatalf("split: %v %v", reports, err)
	}
	if _, err = SplitRawHID([]byte{1, 2, 3}, 3, 2); err == nil {
		t.Fatal("truncated report accepted")
	}
}

func TestNumberProfileCanCoverSmallerGame(t *testing.T) {
	actions := CalibrationActions("numbers", 7)
	if len(actions) != 9 || actions[0] != "SEAT_1" || actions[6] != "SEAT_7" {
		t.Fatalf("wrong actions: %v", actions)
	}
	p := Profile{ID: "hid:test", Descriptor: "hid:test", Mode: "numbers", Mapping: map[string]string{}}
	for i, action := range actions {
		p.Mapping[fmt.Sprintf("u%d", i)] = action
	}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	delete(p.Mapping, "u3")
	if err := p.Validate(); err == nil {
		t.Fatal("gap in number profile accepted")
	}
}
