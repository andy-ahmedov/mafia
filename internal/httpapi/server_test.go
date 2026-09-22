package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestLocalSessionAndSettingsAPI(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "test.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	registry := input.NewRegistry(nil, nil)
	s, err := New(ctx, store, registry, nil, "winraw", func() {})
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	defer func() { closeCtx, cancel := context.WithTimeout(ctx, time.Second); defer cancel(); s.Close(closeCtx) }()
	client := &http.Client{Timeout: 2 * time.Second}
	origin := strings.TrimSuffix(s.BaseURL(), "/")
	do := func(method, path string, body any, cookie *http.Cookie, tab string, requestOrigin string) *http.Response {
		t.Helper()
		var data []byte
		if body != nil {
			data, _ = json.Marshal(body)
		}
		req, err := http.NewRequest(method, s.BaseURL()+strings.TrimPrefix(path, "/"), bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if tab != "" {
			req.Header.Set("X-Mafia-Tab", tab)
		}
		if requestOrigin != "" {
			req.Header.Set("Origin", requestOrigin)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	// Preparation assets must be served as their actual types: the browser
	// rejects the index-page fallback for stylesheets and SVG icons.
	for _, asset := range []struct{ path, contentType string }{
		{"ui/timer-editor.mjs", "text/javascript"},
		{"ui/setup.css", "text/css"},
		{"ui/rules.css", "text/css"},
		{"ui/assets/setup-icons.svg", "image/svg+xml"},
		{"ui/assets/rules-icons/book.svg", "image/svg+xml"},
		{"ui/assets/setup-scene.webp", "image/webp"},
	} {
		resp := do("GET", asset.path, nil, nil, "", "")
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), asset.contentType) {
			t.Errorf("asset %s: status=%d content-type=%q", asset.path, resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	}
	boot := strings.Split(s.BrowserURL(), "#")[1]
	resp := do("POST", "api/session", map[string]string{"token": boot}, nil, "", "http://attacker.invalid")
	if resp.StatusCode != 403 {
		t.Fatalf("bad Origin: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("POST", "api/session", map[string]string{"token": boot}, nil, "", origin)
	if resp.StatusCode != 200 {
		t.Fatalf("session: %d", resp.StatusCode)
	}
	var session struct {
		TabToken string `json:"tabToken"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	cookie := resp.Cookies()[0]
	resp = do("GET", "api/view", nil, cookie, "", "")
	if resp.StatusCode != 401 {
		t.Fatalf("missing tab token: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("GET", "api/view", nil, cookie, session.TabToken, "")
	if resp.StatusCode != 200 {
		t.Fatalf("view: %d", resp.StatusCode)
	}
	var initial view
	if err := json.NewDecoder(resp.Body).Decode(&initial); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if initial.Lab != nil {
		t.Fatal("test roles exposed in production")
	}
	resp = do("POST", "api/commands", map[string]any{"type": "testInput", "commandId": "production-test-input", "connectionId": "sim-01", "action": "pass", "context": "fake"}, cookie, session.TabToken, origin)
	if resp.StatusCode != 400 {
		t.Fatalf("semantic test input in production: %d", resp.StatusCode)
	}
	resp.Body.Close()
	if len(initial.Fields) < 60 || initial.Stage == "" {
		t.Fatal("setup view incomplete")
	}
	resp = do("POST", "api/session", map[string]string{"token": boot}, cookie, "", origin)
	if resp.StatusCode != 409 {
		t.Fatalf("second session: %d", resp.StatusCode)
	}
	resp.Body.Close()
	c := config.Default()
	c.Day.SpeechesEnabled = true
	request := map[string]any{"type": "saveConfig", "commandId": "command-1", "config": c}
	resp = do("POST", "api/commands", request, cookie, session.TabToken, origin)
	if resp.StatusCode != 200 {
		t.Fatalf("save: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("POST", "api/commands", request, cookie, session.TabToken, origin)
	if resp.StatusCode != 200 {
		t.Fatalf("duplicate: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("GET", "api/view", nil, cookie, session.TabToken, "")
	var after view
	if err := json.NewDecoder(resp.Body).Decode(&after); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if !after.Config.Day.SpeechesEnabled || after.ConfigRevision != initial.ConfigRevision+1 {
		t.Fatal("duplicate changed revision or config not saved")
	}
	bad := map[string]any{"type": "saveConfig", "commandId": "command-2", "config": map[string]any{"playerCount": 7}}
	resp = do("POST", "api/commands", bad, cookie, session.TabToken, origin)
	if resp.StatusCode != 422 {
		t.Fatalf("partial config: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("POST", "api/commands", map[string]any{"type": "simulate", "commandId": "command-3", "index": 1, "channel": "B1", "down": true}, cookie, session.TabToken, origin)
	if resp.StatusCode != 400 {
		t.Fatalf("production simulation accepted: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("POST", "api/commands", map[string]any{"type": "startTestGame", "commandId": "command-4"}, cookie, session.TabToken, origin)
	if resp.StatusCode != 400 {
		t.Fatalf("production test game accepted: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("POST", "api/commands", map[string]any{"type": "testName", "commandId": "command-5", "actorPlayerId": 1, "name": "Подмена"}, cookie, session.TabToken, origin)
	if resp.StatusCode != 400 {
		t.Fatalf("browser actor spoof accepted: %d", resp.StatusCode)
	}
	resp.Body.Close()
	resp = do("GET", "ui/app.js", nil, nil, "", "")
	if resp.StatusCode != 200 {
		t.Fatalf("embedded UI: %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestShutdownClosesActiveEventStream(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "stream.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s, err := New(ctx, store, input.NewRegistry(nil, nil), nil, "winraw", func() {})
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve()
	client := &http.Client{Timeout: 2 * time.Second}
	bootstrap := strings.Split(s.BrowserURL(), "#")[1]
	payload, _ := json.Marshal(map[string]string{"token": bootstrap})
	req, err := http.NewRequest("POST", s.BaseURL()+"api/session", bytes.NewReader(payload))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", strings.TrimSuffix(s.BaseURL(), "/"))
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var session struct {
		TabToken string `json:"tabToken"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&session); err != nil {
		t.Fatal(err)
	}
	cookie := resp.Cookies()[0]
	resp.Body.Close()
	req, err = http.NewRequest("GET", s.BaseURL()+"api/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	req.Header.Set("X-Mafia-Tab", session.TabToken)
	stream, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Body.Close()
	if stream.StatusCode != 200 {
		t.Fatalf("stream: %d", stream.StatusCode)
	}
	closeCtx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if err := s.Close(closeCtx); err != nil {
		t.Fatalf("shutdown with open SSE stream: %v", err)
	}
}
