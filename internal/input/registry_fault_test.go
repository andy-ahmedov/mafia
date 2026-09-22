package input

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func connectCalibrationDevice(r *Registry, id, descriptor string, now time.Time) {
	r.apply(context.Background(), Event{Kind: "connected", Device: Device{ConnectionID: id, Descriptor: descriptor, Supported: true}, At: now})
	r.apply(context.Background(), Event{Kind: "report", ConnectionID: id, At: now})
}

func finishFourButtonCalibration(t *testing.T, r *Registry, id string, now time.Time) {
	t.Helper()
	if err := r.StartCalibration(id, "four", 0); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		at := now.Add(time.Duration(i) * 200 * time.Millisecond)
		r.apply(context.Background(), Event{Kind: "report", ConnectionID: id, At: at})
		r.apply(context.Background(), Event{Kind: "report", ConnectionID: id, Pressed: []string{fmt.Sprintf("B%d", i+1)}, At: at.Add(100 * time.Millisecond)})
		r.tick(context.Background(), at.Add(130*time.Millisecond))
		cal := r.Snapshot().Calibration
		if i < 3 && (cal == nil || cal.Done != i+1) {
			t.Fatalf("calibration did not accept button %d: %+v", i+1, cal)
		}
	}
	if cal := r.Snapshot().Calibration; cal != nil {
		t.Fatalf("calibration did not finish: %+v", cal)
	}
}

func TestCalibrationRetryClearsProfileFault(t *testing.T) {
	attempts := 0
	r := NewRegistry(nil, func(_ context.Context, p Profile) error {
		attempts++
		if attempts == 1 {
			return errors.New("temporary write failure")
		}
		return nil
	})
	now := time.Now().Add(time.Hour)
	connectCalibrationDevice(r, "one", "test", now)
	connectCalibrationDevice(r, "same-model", "test", now)
	finishFourButtonCalibration(t, r, "one", now)
	fault := r.Snapshot().Fault
	if !strings.Contains(fault, "temporary write failure") || len(r.Profiles()) != 0 {
		t.Fatalf("failed profile was installed or failure hidden: %+v", r.Snapshot())
	}
	if err := r.StartCalibration("one", "four", 0); err != nil {
		t.Fatal(err)
	}
	r.CancelCalibration()
	if got := r.Snapshot().Fault; got != fault {
		t.Fatalf("starting or canceling calibration cleared unresolved fault: %q", got)
	}
	finishFourButtonCalibration(t, r, "one", now.Add(time.Second))
	if got := r.Snapshot().Fault; got != "" {
		t.Fatalf("successful retry left the resolved profile fault: %q", got)
	}
	if attempts != 2 || r.Profiles()["test"].Mapping["B4"] != "CONFIRM" {
		t.Fatalf("successful profile not installed: attempts=%d profiles=%+v", attempts, r.Profiles())
	}
	for _, device := range r.Snapshot().Devices {
		if device.ProfileID != "test" {
			t.Fatalf("profile was not applied to matching device: %+v", device)
		}
	}
}

func TestCalibrationRetryPreservesOtherProfileFaults(t *testing.T) {
	failures := map[string]bool{"a": true}
	r := NewRegistry(nil, func(_ context.Context, p Profile) error {
		if failures[p.Descriptor] {
			return fmt.Errorf("write failed for %s", p.Descriptor)
		}
		return nil
	})
	now := time.Now().Add(time.Hour)
	connectCalibrationDevice(r, "one", "a", now)
	connectCalibrationDevice(r, "two", "b", now)
	finishFourButtonCalibration(t, r, "one", now)
	finishFourButtonCalibration(t, r, "two", now.Add(time.Second))
	if got := r.Snapshot().Fault; !strings.Contains(got, "write failed for a") {
		t.Fatalf("saving profile b cleared unresolved profile a: %q", got)
	}
	failures["b"] = true
	finishFourButtonCalibration(t, r, "two", now.Add(2*time.Second))
	failures["a"] = false
	finishFourButtonCalibration(t, r, "one", now.Add(3*time.Second))
	if got := r.Snapshot().Fault; !strings.Contains(got, "write failed for b") {
		t.Fatalf("saving profile a cleared unresolved profile b: %q", got)
	}
	failures["b"] = false
	finishFourButtonCalibration(t, r, "two", now.Add(4*time.Second))
	if got := r.Snapshot().Fault; got != "" {
		t.Fatalf("successful retries left a profile fault: %q", got)
	}
}

func TestCalibrationRetryPreservesInputFault(t *testing.T) {
	for _, kind := range []string{"adapter", "queue"} {
		for _, beforeSaveFailure := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/before_save_failure=%t", kind, beforeSaveFailure), func(t *testing.T) {
				p := Profile{ID: "test", Descriptor: "test", Mode: "four", Mapping: map[string]string{
					"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM",
				}}
				failSave := true
				r := NewRegistry(map[string]Profile{p.ID: p}, func(context.Context, Profile) error {
					if failSave {
						return errors.New("temporary write failure")
					}
					return nil
				})
				now := time.Now().Add(time.Hour)
				connectCalibrationDevice(r, "one", p.Descriptor, now)
				inputFault := "adapter stopped"
				if kind == "queue" {
					inputFault = "переполнена очередь игровых нажатий"
				}
				causeInputFault := func() {
					if kind == "adapter" {
						r.setFault(inputFault)
						return
					}
					events := r.GameEvents()
					for i := 0; i <= cap(events); i++ {
						now = now.Add(200 * time.Millisecond)
						r.apply(context.Background(), Event{Kind: "report", ConnectionID: "one", At: now})
						r.apply(context.Background(), Event{Kind: "report", ConnectionID: "one", Pressed: []string{"B4"}, At: now.Add(100 * time.Millisecond)})
						r.tick(context.Background(), now.Add(130*time.Millisecond))
					}
					now = now.Add(time.Second)
				}
				if beforeSaveFailure {
					causeInputFault()
				}
				finishFourButtonCalibration(t, r, "one", now)
				now = now.Add(time.Second)
				if !beforeSaveFailure {
					causeInputFault()
				}
				if got := r.Snapshot().Fault; !strings.Contains(got, inputFault) {
					t.Fatalf("profile failure hid input fault: %q", got)
				}
				failSave = false
				finishFourButtonCalibration(t, r, "one", now)
				if got := r.Snapshot().Fault; !strings.Contains(got, inputFault) {
					t.Fatalf("successful calibration cleared input fault: %q", got)
				}
			})
		}
	}
}
