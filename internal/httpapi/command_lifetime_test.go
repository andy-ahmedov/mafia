package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/match"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestAcceptedPauseSurvivesBrowserDisconnect(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "game.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	service, err := match.New(ctx, store)
	if err != nil {
		t.Fatal(err)
	}
	_, err = service.Create(ctx, config.Default(), "create-game", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	registry := input.NewRegistry(nil, nil)
	s := &Server{store: store, registry: registry, session: "session", tabToken: "tab", receipts: map[string]json.RawMessage{}, lab: &lab{service: service, registry: registry, runID: "test"}}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	body, err := json.Marshal(addressedControl(s.lab, "pause-disconnect", "testPause", ""))
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("POST", "/api/commands", bytes.NewReader(body)).WithContext(cancelled)
	req.AddCookie(&http.Cookie{Name: "mafia_session", Value: "session"})
	req.Header.Set("X-Mafia-Tab", "tab")
	for i := 0; i < 2; i++ {
		req.Body = io.NopCloser(bytes.NewReader(body))
		response := httptest.NewRecorder()
		s.commandsHandler(response, req)
		if response.Code != 200 {
			t.Fatalf("accepted pause lost on disconnect: %d %s", response.Code, response.Body)
		}
	}
	state := service.Snapshot()
	saved, found, err := store.ActiveGame(ctx)
	if err != nil || !found || state.Execution != "PAUSED" || saved.Revision != state.Revision || saved.Execution != "PAUSED" {
		t.Fatalf("pause not durable: memory=%s stored=%s error=%v", state.Execution, saved.Execution, err)
	}
}
