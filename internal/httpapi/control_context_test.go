package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

type labHTTPFixture struct {
	t      *testing.T
	s      *Server
	cookie *http.Cookie
	tab    string
}

func newLabHTTPFixture(t *testing.T) *labHTTPFixture {
	t.Helper()
	return newLabHTTPFixtureAt(t, filepath.Join(t.TempDir(), "lab.sqlite"))
}

func newLabHTTPFixtureAt(t *testing.T, path string) *labHTTPFixture {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	r := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	go r.Run(ctx, source)
	waitFor(t, func() bool { return len(r.Snapshot().Devices) == 15 })
	s, err := New(ctx, store, r, source, "simulated", func() {})
	if err != nil {
		cancel()
		store.Close()
		t.Fatal(err)
	}
	go s.Serve()
	t.Cleanup(func() {
		cancel()
		ctx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if err := s.Close(ctx); err != nil {
			t.Error(err)
		}
		store.Close()
	})
	f := &labHTTPFixture{t: t, s: s}
	resp := f.request("POST", "/api/session", map[string]string{"token": s.bootstrap})
	if resp.Code != 200 {
		t.Fatal(resp.Body.String())
	}
	var session struct {
		TabToken string `json:"tabToken"`
	}
	if err := json.Unmarshal(resp.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	f.cookie, f.tab = resp.Result().Cookies()[0], session.TabToken
	return f
}

func (f *labHTTPFixture) request(method, path string, body any) *httptest.ResponseRecorder {
	f.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		f.t.Fatal(err)
	}
	req := httptest.NewRequest(method, f.s.BaseURL()+path[1:], bytes.NewReader(data))
	req.Header.Set("Origin", "http://"+f.s.host)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mafia-Tab", f.tab)
	if f.cookie != nil {
		req.AddCookie(f.cookie)
	}
	w := httptest.NewRecorder()
	f.s.handler().ServeHTTP(w, req)
	return w
}

func addressedControl(l *lab, id, kind, name string) command {
	l.syncContext()
	s := l.state()
	req := command{Type: kind, CommandID: id, Name: name, GameID: s.GameID, Context: l.contextToken()}
	if w := s.Current(); w != nil {
		req.WindowID = w.ID
	}
	return req
}

func sendLabControl(ctx context.Context, l *lab, id, kind, name string) error {
	return l.command(ctx, addressedControl(l, id, "", name), kind)
}

func (f *labHTTPFixture) accepted(req command) {
	f.t.Helper()
	resp := f.request("POST", "/api/commands", req)
	if resp.Code != 200 {
		f.t.Fatalf("%s: %d %s", req.Type, resp.Code, resp.Body)
	}
}

func (f *labHTTPFixture) rejectedUnchanged(req command) {
	f.t.Helper()
	before := f.s.lab.state()
	resp := f.request("POST", "/api/commands", req)
	if resp.Code != 400 {
		f.t.Fatalf("stale %s accepted: %d %s", req.Type, resp.Code, resp.Body)
	}
	after := f.s.lab.state()
	// The live clock may checkpoint between HTTP requests without a game action.
	before.Revision, after.Revision = 0, 0
	if w := before.Current(); w != nil && after.Current() != nil {
		before.Plan[before.PlanIndex].RemainingMS = 0
		after.Plan[after.PlanIndex].RemainingMS = 0
	}
	if !reflect.DeepEqual(before, after) {
		f.t.Fatal("rejected control changed game state")
	}
}

func TestControlsRejectPreviousGame(t *testing.T) {
	for _, kind := range []string{"testAbort", "testPause", "testName"} {
		t.Run(kind, func(t *testing.T) {
			f := newLabHTTPFixture(t)
			f.accepted(command{Type: "startTestGame", CommandID: "create-first-game"})
			old := addressedControl(f.s.lab, "delayed-control", kind, "Старое имя")
			f.accepted(addressedControl(f.s.lab, "abort-first-game", "testAbort", ""))
			f.accepted(command{Type: "startTestGame", CommandID: "create-second-game"})
			f.rejectedUnchanged(old)
		})
	}
}

func TestControlsRequireCompleteCurrentAddress(t *testing.T) {
	for _, part := range []string{"game", "context", "window"} {
		t.Run(part, func(t *testing.T) {
			f := newLabHTTPFixture(t)
			f.accepted(command{Type: "startTestGame", CommandID: "create-address-game"})
			req := addressedControl(f.s.lab, "invalid-address", "testAbort", "")
			switch part {
			case "game":
				req.GameID = ""
			case "context":
				req.Context = ""
			case "window":
				req.WindowID = 999
			}
			f.rejectedUnchanged(req)
		})
	}
}

func TestOldResumeCannotResumeLaterPause(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.accepted(command{Type: "startTestGame", CommandID: "create-resume-game"})
	f.accepted(addressedControl(f.s.lab, "first-pause", "testPause", ""))
	old := addressedControl(f.s.lab, "delayed-resume", "testResume", "")
	f.accepted(addressedControl(f.s.lab, "first-resume", "testResume", ""))
	f.accepted(addressedControl(f.s.lab, "second-pause", "testPause", ""))
	f.rejectedUnchanged(old)
}

func TestOldNameCannotNameNextSeat(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.accepted(command{Type: "startTestGame", CommandID: "create-name-game"})
	old := addressedControl(f.s.lab, "delayed-name", "testName", "Старое имя")
	f.accepted(addressedControl(f.s.lab, "fresh-name", "testName", "Первый"))
	f.accepted(command{Type: "testInput", CommandID: "confirm-first-card", Context: f.s.lab.project().Context, ConnectionID: "sim-01", Action: "confirm"})
	f.rejectedUnchanged(old)
}

func TestControlReplayAfterCacheEvictionAndNewGame(t *testing.T) {
	f := newLabHTTPFixture(t)
	f.accepted(command{Type: "startTestGame", CommandID: "create-replay-game"})
	accepted := addressedControl(f.s.lab, "accepted-abort", "testAbort", "")
	f.accepted(accepted)
	f.accepted(command{Type: "startTestGame", CommandID: "create-after-abort"})
	f.s.mu.Lock()
	f.s.receipts = map[string]json.RawMessage{}
	f.s.mu.Unlock()
	before := f.s.lab.state()
	f.accepted(accepted)
	if !reflect.DeepEqual(before, f.s.lab.state()) {
		t.Fatal("acknowledged old abort changed the next game")
	}
}

// Reach real active windows without sleeping through narration and the opening barrier.
func startVotingGame(t *testing.T, f *labHTTPFixture) {
	t.Helper()
	c := config.Presets()["Домашняя, 5"]
	c.Start.MafiaIntroduction = false
	c.Day.DiscussionEnabled = false
	c.Defense.Enabled = false
	c.Voting.CandidateSource = "all_alive"
	c.Voting.InputMode = "simultaneous"
	startDealtLabGame(t, f, c)
}

func startDealtLabGame(t *testing.T, f *labHTTPFixture, c config.GameConfig) {
	t.Helper()
	l := f.s.lab
	ctx := context.Background()
	if err := l.start(ctx, c, "create-voting-game"); err != nil {
		t.Fatal(err)
	}
	for seat := 1; seat <= c.PlayerCount; seat++ {
		f.accepted(addressedControl(l, fmt.Sprintf("name-seat-%d", seat), "testName", fmt.Sprintf("Игрок %d", seat)))
		f.accepted(command{Type: "testInput", CommandID: fmt.Sprintf("card-seat-%d", seat), Context: l.project().Context, ConnectionID: fmt.Sprintf("sim-%02d", seat), Action: "confirm"})
	}
	for seat := 1; seat <= c.PlayerCount; seat++ {
		f.accepted(command{Type: "testInput", CommandID: fmt.Sprintf("ready-seat-%d", seat), Context: l.project().Context, ConnectionID: fmt.Sprintf("sim-%02d", seat), Action: "ready"})
	}
}

func TestOldSkipCannotFinishNextWindow(t *testing.T) {
	f := newLabHTTPFixture(t)
	startVotingGame(t, f)
	l := f.s.lab
	w := l.state().Current()
	if err := l.finishCue(context.Background(), "finish-first-cue", w.ID, w.CueID); err != nil {
		t.Fatal(err)
	}
	old := addressedControl(l, "delayed-skip", "testSkip", "")
	f.accepted(addressedControl(l, "skip-first-window", "testSkip", ""))
	w = l.state().Current()
	if err := l.finishCue(context.Background(), "finish-next-cue", w.ID, w.CueID); err != nil {
		t.Fatal(err)
	}
	f.rejectedUnchanged(old)
	if l.state().Current().Status != "active" {
		t.Fatal("current window no longer active")
	}
}
