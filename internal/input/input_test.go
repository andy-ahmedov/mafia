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
