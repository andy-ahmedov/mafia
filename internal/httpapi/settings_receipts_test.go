package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestSettingsReceiptsSurviveEvictionAndRestart(t *testing.T) {
	for _, kind := range []string{"saveConfig", "loadPreset", "savePreset"} {
		t.Run(kind, func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "settings.sqlite")
			var f *labHTTPFixture
			closeServer := func() {
				if f == nil {
					return
				}
				closeCtx, cancel := context.WithTimeout(ctx, time.Second)
				defer cancel()
				if err := f.s.Close(closeCtx); err != nil {
					t.Fatal(err)
				}
				if err := f.s.store.Close(); err != nil {
					t.Fatal(err)
				}
				f = nil
			}
			openServer := func() {
				store, err := storage.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				s, err := New(ctx, store, input.NewRegistry(nil, nil), nil, "winraw", func() {})
				if err != nil {
					t.Fatal(err)
				}
				go s.Serve()
				// The restarted process has a fresh authorized session and no memory receipts.
				s.mu.Lock()
				s.session, s.tabToken = "session", "tab"
				s.mu.Unlock()
				f = &labHTTPFixture{t: t, s: s, cookie: &http.Cookie{Name: "mafia_session", Value: "session"}, tab: "tab"}
			}
			openServer()
			defer closeServer()
			send := func(req any) {
				t.Helper()
				response := f.request("POST", "/api/commands", req)
				if response.Code != 200 {
					t.Fatalf("command: %d %s", response.Code, response.Body)
				}
			}
			older, newer := config.Default(), config.Default()
			older.MaxDays, newer.MaxDays = 20, 21
			send(map[string]any{"type": "saveConfig", "commandId": "seed-config", "config": older})
			send(map[string]any{"type": "savePreset", "commandId": "seed-preset", "name": "custom"})
			original := map[string]any{"type": kind, "commandId": "original-setting", "name": "custom", "config": older}
			send(original)
			send(map[string]any{"type": "saveConfig", "commandId": "newer-config", "config": newer})
			send(map[string]any{"type": "savePreset", "commandId": "newer-preset", "name": "custom"})
			current := newer
			if kind != "saveConfig" {
				current.MaxDays = 23
				send(map[string]any{"type": "saveConfig", "commandId": "latest-current", "config": current})
			}
			checkUnchanged := func() {
				t.Helper()
				memory := f.s.config
				persisted, err := f.s.store.LoadConfig(ctx)
				if err != nil {
					t.Fatal(err)
				}
				presets, err := f.s.store.ListPresets(ctx)
				if err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(memory, current) || !reflect.DeepEqual(persisted, current) || !reflect.DeepEqual(presets["custom"], newer) {
					t.Fatalf("old %s changed latest settings: memory=%d stored=%d preset=%d", kind, memory.MaxDays, persisted.MaxDays, presets["custom"].MaxDays)
				}
			}
			// Fill through the actual HTTP handler, not a manually emptied cache.
			for i := 0; i < 1002; i++ {
				send(map[string]any{"type": "cancelCalibration", "commandId": fmt.Sprintf("evict-%04d", i)})
			}
			revision := f.s.configRevision
			send(original)
			checkUnchanged()
			if f.s.configRevision != revision {
				t.Fatal("replay changed config revision")
			}
			closeServer()
			openServer()
			// savePreset must not capture whatever happens to be current on replay.
			if kind == "savePreset" {
				send(map[string]any{"type": "saveConfig", "commandId": "different-current", "config": older})
				send(original)
				presets, err := f.s.store.ListPresets(ctx)
				if err != nil || !reflect.DeepEqual(presets["custom"], newer) {
					t.Fatalf("replay overwrote preset after restart: %v", err)
				}
			} else {
				send(original)
				checkUnchanged()
				if f.s.configRevision != 0 {
					t.Fatal("replay incremented fresh process revision")
				}
			}
		})
	}
}

func TestSettingsReplayPrecedesActiveGameLock(t *testing.T) {
	f := newLabHTTPFixture(t)
	c := config.Default()
	req := map[string]any{"type": "saveConfig", "commandId": "saved-before-game", "config": c}
	response := f.request("POST", "/api/commands", req)
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	response = f.request("POST", "/api/commands", map[string]any{"type": "startTestGame", "commandId": "create-after-config"})
	if response.Code != 200 {
		t.Fatal(response.Body.String())
	}
	f.s.mu.Lock()
	f.s.receipts = map[string]json.RawMessage{}
	revision := f.s.configRevision
	f.s.mu.Unlock()
	response = f.request("POST", "/api/commands", req)
	if response.Code != 200 {
		t.Fatalf("accepted settings replay blocked by game: %d %s", response.Code, response.Body)
	}
	if f.s.configRevision != revision {
		t.Fatal("replay changed revision during game")
	}
	req["commandId"] = "fresh-during-game"
	response = f.request("POST", "/api/commands", req)
	if response.Code != 400 {
		t.Fatalf("new settings bypassed game lock: %d", response.Code)
	}
}
