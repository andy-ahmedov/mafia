package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
	"github.com/andy-ahmedov/mafia/internal/match"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func waitFor(t *testing.T, condition func() bool) {
	t.Helper()
	limit := time.Now().Add(2 * time.Second)
	for time.Now().Before(limit) {
		if condition() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for simulated input")
}

func TestSimulatedGameAvailableOnlyThroughAuthorizedLocalSession(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := storage.Open(filepath.Join(t.TempDir(), "api-lab.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	registry := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	go registry.Run(ctx, source)
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	server, err := New(ctx, store, registry, source, "simulated", func() {})
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	defer func() { closeCtx, stop := context.WithTimeout(ctx, time.Second); defer stop(); server.Close(closeCtx) }()
	origin := strings.TrimSuffix(server.BaseURL(), "/")
	client := &http.Client{Timeout: 2 * time.Second}
	audioResponse, err := client.Get(server.BaseURL() + "ui/audio/sound_check.wav")
	if err != nil {
		t.Fatal(err)
	}
	audioBytes, err := io.ReadAll(audioResponse.Body)
	audioResponse.Body.Close()
	if err != nil || audioResponse.StatusCode != 200 || audioResponse.Header.Get("Content-Type") != "audio/wav" || len(audioBytes) < 44 || string(audioBytes[:4]) != "RIFF" {
		t.Fatalf("embedded voice unavailable: status=%d bytes=%d err=%v", audioResponse.StatusCode, len(audioBytes), err)
	}
	var cookie *http.Cookie
	tab := ""
	do := func(path string, body any) *http.Response {
		t.Helper()
		data, _ := json.Marshal(body)
		req, err := http.NewRequest("POST", server.BaseURL()+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Origin", origin)
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if tab != "" {
			req.Header.Set("X-Mafia-Tab", tab)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	resp := do("api/commands", map[string]any{"type": "startTestGame", "commandId": "start-before-session"})
	if resp.StatusCode != 401 {
		t.Fatalf("unauthorized lab start: %d", resp.StatusCode)
	}
	resp.Body.Close()
	bootstrap := strings.Split(server.BrowserURL(), "#")[1]
	resp = do("api/session", map[string]string{"token": bootstrap})
	if resp.StatusCode != 200 {
		t.Fatalf("session: %d", resp.StatusCode)
	}
	var session struct {
		TabToken string `json:"tabToken"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	cookie = resp.Cookies()[0]
	tab = session.TabToken
	resp.Body.Close()
	resp = do("api/commands", map[string]any{"type": "startTestGame", "commandId": "start-lab-001"})
	if resp.StatusCode != 200 {
		t.Fatalf("test start: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("api/commands", addressedControl(server.lab, "name-lab-001", "testName", "Игрок 1"))
	if resp.StatusCode != 200 {
		t.Fatalf("name: %d", resp.StatusCode)
	}
	resp.Body.Close()
	viewReq, err := http.NewRequest("GET", server.BaseURL()+"api/view", nil)
	if err != nil {
		t.Fatal(err)
	}
	viewReq.AddCookie(cookie)
	viewReq.Header.Set("X-Mafia-Tab", tab)
	resp, err = client.Do(viewReq)
	if err != nil {
		t.Fatal(err)
	}
	var v view
	if err := json.NewDecoder(resp.Body).Decode(&v); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if v.Lab == nil || !v.Lab.Active || v.Lab.Phase != "DEAL" || v.Lab.CardRole == "" || v.Lab.Players[1].Name != "" {
		t.Fatalf("wrong lab projection: %+v", v.Lab)
	}
	resp = do("api/commands", map[string]any{"type": "testName", "commandId": "spoof-001", "name": "Подмена", "actorPlayerId": 2})
	if resp.StatusCode != 400 {
		t.Fatalf("browser actor spoof: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("api/commands", map[string]any{"type": "startCalibration", "commandId": "calibrate-active-001", "connectionId": "sim-01", "mode": "four"})
	if resp.StatusCode != 400 {
		t.Fatalf("calibration during active game: %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestSimulatedButtonRoutesToOwningSeatThroughRegistry(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	path := filepath.Join(t.TempDir(), "lab.sqlite")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	registry := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	go registry.Run(ctx, source)
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	l, err := newLab(ctx, store, registry)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	c := config.Presets()["Домашняя, 5"]
	if err := l.start(ctx, c, "create-lab-001"); err != nil {
		t.Fatal(err)
	}
	if err := sendLabControl(ctx, l, "name-lab-001", "name", "Игрок 1"); err != nil {
		t.Fatal(err)
	}
	if v := l.project(); v.CardRole == "" || len(v.Players) != 5 || v.Players[1].Name != "" {
		t.Fatalf("wrong private card projection: %+v", v)
	}
	visibleCardStamp := l.stamp()
	waitFor(t, func() bool { return l.stamp() != visibleCardStamp })
	if err := sendLabControl(ctx, l, "pause-visible-card-001", "pause", ""); err != nil {
		t.Fatal(err)
	}
	if v := l.project(); v.CardRole != "" || v.CardVisible || v.Window != nil {
		t.Fatal("pause exposed a visible card")
	}
	if err := sendLabControl(ctx, l, "resume-visible-card-001", "resume", ""); err != nil {
		t.Fatal(err)
	}
	if v := l.project(); v.CardRole != "" || v.Phase != "DEAL" {
		t.Fatal("resume should keep the card hidden until its owner reveals it")
	}
	press := func(index int, channel string) {
		t.Helper()
		time.Sleep(150 * time.Millisecond)
		if err := source.Set(index, channel, true); err != nil {
			t.Fatal(err)
		}
		time.Sleep(80 * time.Millisecond)
		if err := source.Set(index, channel, false); err != nil {
			t.Fatal(err)
		}
	}
	press(1, "B3")
	waitFor(t, func() bool { return l.project().CardRole != "" })
	press(2, "B4")
	if l.state().DealSeat != 1 {
		t.Fatal("another virtual controller confirmed this card")
	}
	press(1, "B4")
	waitFor(t, func() bool { return l.state().DealSeat == 2 })
	if l.state().Players[0].Name != "Игрок 1" || !l.state().Players[0].CardConfirmed {
		t.Fatal("own controller did not persist card confirmation")
	}
	if v := l.project(); v.CardRole != "" {
		t.Fatal("confirmed card leaked to next seat")
	}
	if err := sendLabControl(ctx, l, "pause-lab-001", "pause", ""); err != nil {
		t.Fatal(err)
	}
	if v := l.project(); v.Execution != "PAUSED" || v.CardRole != "" || v.Window != nil {
		t.Fatal("pause exposed private data")
	}
	l.close()
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	recovered, err := match.New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	state := recovered.Snapshot()
	if state.Execution != "PAUSED" || state.DealSeat != 2 || !state.Players[0].CardConfirmed || state.DealCardVisible {
		t.Fatal("simulated party did not recover safely")
	}
}

func TestRecordedCueMustFinishBeforeGameTimerStarts(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := storage.Open(filepath.Join(t.TempDir(), "voice.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	registry := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	go registry.Run(ctx, source)
	waitFor(t, func() bool { return len(registry.Snapshot().Devices) == 15 })
	l, err := newLab(ctx, store, registry)
	if err != nil {
		t.Fatal(err)
	}
	defer l.close()
	if err := l.start(ctx, config.Presets()["Домашняя, 5"], "voice-game-start"); err != nil {
		t.Fatal(err)
	}
	for seat := 1; seat <= 5; seat++ {
		if err := sendLabControl(ctx, l, fmt.Sprintf("voice-name-%d", seat), "name", fmt.Sprintf("Игрок %d", seat)); err != nil {
			t.Fatal(err)
		}
		if _, err := l.service.Dispatch(ctx, game.Command{ID: fmt.Sprintf("voice-card-%d", seat), GameID: l.state().GameID, Kind: "card_confirm", Actor: seat}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for seat := 1; seat <= 5; seat++ {
		if _, err := l.service.Dispatch(ctx, game.Command{ID: fmt.Sprintf("voice-ready-%d", seat), GameID: l.state().GameID, Kind: "ready", Actor: seat}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	w := l.state().Current()
	if w == nil || w.Status != "announcing" || w.DeadlineMS != 0 {
		t.Fatalf("timer started before narration: %+v", w)
	}
	if cue := l.project().Cue; cue == nil || cue.ID != w.CueID || len(cue.Clips) == 0 {
		t.Fatalf("recorded cue not projected: %+v", cue)
	}
	if err := l.finishCue(ctx, "voice-stale-cue", w.ID, "old-cue"); err == nil {
		t.Fatal("stale audio completion accepted")
	}
	if err := l.finishCue(ctx, "voice-valid-cue", w.ID, w.CueID); err != nil {
		t.Fatal(err)
	}
	if err := l.finishCue(ctx, "voice-valid-cue", w.ID, w.CueID); err != nil {
		t.Fatalf("duplicate completion was not idempotent: %v", err)
	}
	w = l.state().Current()
	if w.Status != "active" || w.DeadlineMS <= time.Now().UnixMilli() {
		t.Fatalf("timer did not start after narration: %+v", w)
	}
}
