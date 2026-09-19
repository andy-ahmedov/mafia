package httpapi

// Optional real-server fixture for browser acceptance. No authentication or
// audio bypasses are added to the application. Enabled only by the test runner.
import (
	"context"
	"github.com/andy-ahmedov/mafia/internal/input"
	"github.com/andy-ahmedov/mafia/internal/input/simulated"
	"github.com/andy-ahmedov/mafia/internal/storage"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBrowserHarness(t *testing.T) {
	out := os.Getenv("MAFIA_BROWSER_URL_FILE")
	if out == "" {
		t.Skip("opt-in browser fixture")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	store, err := storage.Open(filepath.Join(t.TempDir(), "browser.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	registry := input.NewRegistry(map[string]input.Profile{p.ID: p}, nil)
	source := simulated.New()
	go registry.Run(ctx, source)
	server, err := New(ctx, store, registry, source, "simulated", cancel)
	if err != nil {
		t.Fatal(err)
	}
	go server.Serve()
	defer func() {
		c, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		server.Close(c)
	}()
	if err = os.WriteFile(out, []byte(server.BrowserURL()), 0600); err != nil {
		t.Fatal(err)
	}
	<-ctx.Done()
}
