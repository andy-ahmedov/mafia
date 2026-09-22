package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
)

type projectedTimerSettings struct {
	Base        config.Timers `json:"base"`
	Effective   config.Timers `json:"effective"`
	Revision    uint64        `json:"revision"`
	Application string        `json:"application"`
}

func timerSettingsFromHTTP(t *testing.T, f *labHTTPFixture) *projectedTimerSettings {
	t.Helper()
	response := f.request("GET", "/api/view", nil)
	if response.Code != http.StatusOK {
		t.Fatalf("view: %d %s", response.Code, response.Body)
	}
	var result struct {
		Lab struct {
			TimerSettings *projectedTimerSettings `json:"timerSettings"`
		} `json:"lab"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	return result.Lab.TimerSettings
}

func timerAdjustmentRequest(l *lab, id string, timers *config.Timers) map[string]any {
	v := l.project()
	windowID := uint64(0)
	if v.Window != nil {
		windowID = v.Window.ID
	}
	return map[string]any{
		"type": "testAdjustTimers", "commandId": id, "gameId": v.GameID,
		"context": v.Context, "windowId": windowID,
		"expectedRevision": v.Revision, "timers": timers,
	}
}

func acceptTimerAdjustment(t *testing.T, f *labHTTPFixture, req map[string]any) {
	t.Helper()
	response := f.request("POST", "/api/commands", req)
	if response.Code != http.StatusOK {
		t.Fatalf("adjust timers: %d %s", response.Code, response.Body)
	}
}

func TestTimerAdjustmentsApplyPausedAndProject(t *testing.T) {
	f := newLabHTTPFixture(t)
	if got := timerSettingsFromHTTP(t, f); got != nil {
		t.Fatalf("timer settings exposed without a game: %+v", got)
	}
	startVotingGame(t, f)
	l := f.s.lab
	base := l.state().Config.Timers
	initial := timerSettingsFromHTTP(t, f)
	if initial == nil || initial.Base != base || initial.Effective != base || initial.Revision != l.state().Revision || initial.Application == "" {
		t.Fatalf("initial timer projection: %+v", initial)
	}
	f.accepted(addressedControl(l, "pause-to-edit-timers", "testPause", ""))
	before := l.state()
	changed := base
	changed.DaySpeechSec++
	changed.RoleCardAutoHideSec++
	changed.MafiaActionSec++
	acceptTimerAdjustment(t, f, timerAdjustmentRequest(l, "accepted-timers", &changed))
	after := l.state()
	want := game.Clone(before)
	want.TimerOverrides = &changed
	want.Revision++
	if !reflect.DeepEqual(after, want) {
		t.Fatal("timer adjustment changed more than the separate overrides and revision")
	}
	v := timerSettingsFromHTTP(t, f)
	if v == nil || v.Base != base || v.Effective != changed || v.Revision != after.Revision || v.Application != initial.Application {
		t.Fatalf("accepted timer projection: %+v", v)
	}
	if f.s.config.Timers != base {
		t.Fatal("timer amendment rewrote the setup configuration")
	}
}

func TestTimerAdjustmentsRejectInvalidOrStaleCommands(t *testing.T) {
	for _, scenario := range []string{"running", "missing_timers", "missing_revision", "stale_revision", "wrong_game", "wrong_context", "wrong_window", "invalid_timer", "ended_game"} {
		t.Run(scenario, func(t *testing.T) {
			f := newLabHTTPFixture(t)
			f.accepted(command{Type: "startTestGame", CommandID: "create-timer-validation"})
			l := f.s.lab
			if scenario != "running" {
				f.accepted(addressedControl(l, "pause-timer-validation", "testPause", ""))
			}
			if scenario == "ended_game" {
				f.accepted(addressedControl(l, "abort-timer-validation", "testAbort", ""))
			}
			changed := l.state().Config.Timers
			changed.SleepSec++
			req := timerAdjustmentRequest(l, "rejected-timer-edit", &changed)
			wantStatus := http.StatusBadRequest
			switch scenario {
			case "missing_timers":
				delete(req, "timers")
			case "missing_revision":
				delete(req, "expectedRevision")
			case "stale_revision":
				req["expectedRevision"] = l.state().Revision - 1
			case "wrong_game":
				req["gameId"] = "a-different-game"
			case "wrong_context":
				req["context"] = "old-context"
			case "wrong_window":
				req["windowId"] = uint64(1234)
			case "invalid_timer":
				changed.SleepSec = 0
				wantStatus = http.StatusUnprocessableEntity
			}
			before := l.state()
			response := f.request("POST", "/api/commands", req)
			if response.Code != wantStatus {
				t.Fatalf("status=%d want=%d body=%s", response.Code, wantStatus, response.Body)
			}
			if !reflect.DeepEqual(before, l.state()) {
				t.Fatal("rejected timer change mutated the match")
			}
			if scenario == "invalid_timer" && !strings.Contains(response.Body.String(), `"path":"timers.sleepSec"`) {
				t.Fatalf("validation did not identify the timer field: %s", response.Body)
			}
			if found, err := l.service.Receipt(context.Background(), "rejected-timer-edit"); err != nil || found {
				t.Fatalf("rejection stored a successful receipt: found=%t err=%v", found, err)
			}
			if scenario == "invalid_timer" {
				changed.SleepSec = before.Config.Timers.SleepSec + 1
				acceptTimerAdjustment(t, f, req)
			}
		})
	}
}

func TestTimerAdjustmentsRejectStaleDraftWithinSamePause(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.accepted(command{Type: "startTestGame", CommandID: "create-stale-timers"})
	l := f.s.lab
	f.accepted(addressedControl(l, "pause-stale-timers", "testPause", ""))
	changed := l.state().Config.Timers
	changed.DaySpeechSec++
	old := timerAdjustmentRequest(l, "stale-timer-draft", &changed)
	latest := changed
	latest.DaySpeechSec++
	acceptTimerAdjustment(t, f, timerAdjustmentRequest(l, "latest-timer-draft", &latest))
	before := l.state()
	if l.contextToken() != old["context"] {
		t.Fatal("fixture did not preserve the same pause context")
	}
	response := f.request("POST", "/api/commands", old)
	if response.Code != http.StatusBadRequest || !reflect.DeepEqual(before, l.state()) {
		t.Fatalf("stale draft overwrote newer adjustment: %d %s", response.Code, response.Body)
	}
}

func TestTimerAdjustmentsPreserveFrozenPlans(t *testing.T) {
	for _, phase := range []string{"day", "vote", "night"} {
		t.Run(phase, func(t *testing.T) {
			f := newLabHTTPFixture(t)
			if phase == "day" {
				c := config.Presets()["Домашняя, 5"]
				c.Start.MafiaIntroduction = false
				c.Day.SpeechesEnabled = true
				startDealtLabGame(t, f, c)
			} else {
				startVotingGame(t, f)
			}
			l := f.s.lab
			planReady := func() bool {
				s := l.state()
				switch phase {
				case "vote":
					return s.VoteTimers != nil
				case "night":
					return s.NightTimers != nil
				default:
					return s.Current() != nil && s.Current().Kind == "speech"
				}
			}
			for step := 0; step < 30 && !planReady(); step++ {
				w := l.state().Current()
				if w == nil {
					t.Fatal("game ended before the requested frozen plan")
				}
				if err := l.finishCue(context.Background(), fmt.Sprintf("timers-cue-%d", step), w.ID, w.CueID); err != nil {
					t.Fatal(err)
				}
				if w.DurationMS == 0 {
					// Feedback ends on the live clock as soon as its cue finishes.
					// Do not race that automatic transition with a manual skip.
					waitFor(t, func() bool {
						current := l.state().Current()
						return current == nil || current.ID != w.ID
					})
					continue
				}
				f.accepted(addressedControl(l, fmt.Sprintf("timers-skip-%d", step), "testSkip", ""))
			}
			if !planReady() {
				t.Fatal("requested frozen plan was not reached")
			}
			f.accepted(addressedControl(l, "pause-frozen-plan", "testPause", ""))
			before := l.state()
			changed := before.Config.Timers
			changed.DaySpeechSec++
			changed.VoteSimultaneousSec++
			changed.MafiaActionSec++
			changed.SleepSec++
			acceptTimerAdjustment(t, f, timerAdjustmentRequest(l, "adjust-frozen-plan", &changed))
			want := game.Clone(before)
			want.TimerOverrides, want.Revision = &changed, before.Revision+1
			if !reflect.DeepEqual(want, l.state()) {
				t.Fatal("adjustment changed the current plan, frozen timers or accepted game state")
			}
			application := timerSettingsFromHTTP(t, f).Application
			for _, privateRole := range []string{"mafia", "doctor", "detective", "maniac", "don", "мафи", "доктор", "комиссар", "маньяк", "дон"} {
				if strings.Contains(strings.ToLower(application), privateRole) {
					t.Fatalf("timer application exposes a private role: %s", application)
				}
			}
		})
	}
}

func TestTimerAdjustmentsPersistAndReplayBeforeValidation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "timer-recovery.sqlite")
	f := newLabHTTPFixtureAt(t, path)
	f.accepted(command{Type: "startTestGame", CommandID: "create-timer-recovery"})
	l := f.s.lab
	f.accepted(addressedControl(l, "pause-timer-recovery", "testPause", ""))
	base := l.state().Config.Timers
	changed := base
	changed.RoleCardAutoHideSec++
	original := timerAdjustmentRequest(l, "persisted-timer-edit", &changed)
	acceptTimerAdjustment(t, f, original)
	latest := changed
	latest.DaySpeechSec++
	acceptTimerAdjustment(t, f, timerAdjustmentRequest(l, "newer-timer-edit", &latest))
	before := l.state()
	closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := f.s.Close(closeCtx); err != nil {
		t.Fatal(err)
	}
	if err := f.s.store.Close(); err != nil {
		t.Fatal(err)
	}
	f = newLabHTTPFixtureAt(t, path)
	l = f.s.lab
	if !reflect.DeepEqual(before, l.state()) {
		t.Fatal("SQLite reopen changed the paused match or timer amendments")
	}
	v := timerSettingsFromHTTP(t, f)
	if v == nil || v.Base != base || v.Effective != latest || v.Revision != before.Revision {
		t.Fatalf("recovered projection lost accepted settings: %+v", v)
	}
	// The old process context and revision are stale, and invalid timer data
	// must not replace the already committed command's acknowledgement.
	original["timers"] = nil
	acceptTimerAdjustment(t, f, original)
	if !reflect.DeepEqual(before, l.state()) {
		t.Fatal("replayed amendment changed the recovered state")
	}
	f.accepted(addressedControl(l, "abort-timer-recovery", "testAbort", ""))
	f.accepted(command{Type: "startTestGame", CommandID: "next-timer-game"})
	f.s.mu.Lock()
	f.s.receipts = map[string]json.RawMessage{}
	f.s.mu.Unlock()
	before = l.state()
	acceptTimerAdjustment(t, f, original)
	if !reflect.DeepEqual(before, l.state()) {
		t.Fatal("replayed old amendment changed the next match")
	}
}

func TestTimerAdjustmentsRequireLab(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.s.lab.close()
	f.s.lab = nil
	timers := config.Default().Timers
	response := f.request("POST", "/api/commands", map[string]any{"type": "testAdjustTimers", "commandId": "disabled-lab-timers", "timers": timers})
	if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "стенд выключен") {
		t.Fatalf("timer endpoint without lab: %d %s", response.Code, response.Body)
	}
}
