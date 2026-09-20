package storage_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/internal/match"
	"github.com/andy-ahmedov/mafia/internal/storage"
)

func TestCorruptSnapshotCannotBeLoadedOrReplaced(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "corrupt.sqlite")
	store, err := storage.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	state, err := game.Create(config.Default(), "saved-game", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	if err = store.CreateGame(ctx, state, "create"); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, tc := range []struct {
		name   string
		mutate func(*game.State)
	}{
		{"deal index", func(s *game.State) { s.DealSeat = len(s.Players) + 1 }},
		{"candidate", func(s *game.State) {
			s.Phase = "DAY_VOTE"
			s.Stage = "vote"
			s.Day = 1
			s.Round = 1
			s.NextWindowID = 2
			s.Plan = []game.Window{{ID: 1, CueID: s.GameID + ":1", Kind: "vote", Status: "announcing", Actors: []int{1}, Candidates: []int{99}}}
		}},
		{"resume index", func(s *game.State) { s.ResumeIndex = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := game.Clone(state)
			tc.mutate(&bad)
			data, err := json.Marshal(bad)
			if err != nil {
				t.Fatal(err)
			}
			// Model corruption outside application writes, without touching user data.
			if _, err = db.ExecContext(ctx, "UPDATE games SET snapshot=? WHERE game_id=?", data, state.GameID); err != nil {
				t.Fatal(err)
			}
			assertUnchanged := func() {
				t.Helper()
				var got []byte
				var revision uint64
				var status string
				if err := db.QueryRowContext(ctx, "SELECT snapshot,revision,status FROM games WHERE game_id=?", state.GameID).Scan(&got, &revision, &status); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, data) || revision != state.Revision || status != "active" {
					t.Fatal("rejected recovery changed stored snapshot or metadata")
				}
				var count int
				if err := db.QueryRowContext(ctx, "SELECT count(*) FROM command_receipts").Scan(&count); err != nil {
					t.Fatal(err)
				}
				if count != 1 {
					t.Fatal("rejected recovery wrote a command receipt")
				}
			}
			if _, err := store.LoadGame(ctx, state.GameID); err == nil || !strings.Contains(err.Error(), "invalid game snapshot") {
				t.Fatalf("want descriptive snapshot error, got %v", err)
			}
			if _, found, err := store.ActiveGame(ctx); err == nil || found {
				t.Fatalf("invalid active game accepted: %v %v", found, err)
			}
			service, err := match.New(ctx, store)
			if err == nil || service != nil {
				t.Fatalf("corrupt game became a usable service: %v", err)
			}
			assertUnchanged()
			replacement := game.Clone(state)
			replacement.GameID = "replacement"
			if err := store.CreateGame(ctx, replacement, "replacement"); err == nil {
				t.Fatal("corrupt active game was silently replaced")
			}
			assertUnchanged()
		})
	}
}

func TestInvalidWritesDoNotChangeSnapshotOrReceipts(t *testing.T) {
	ctx := context.Background()
	store, err := storage.Open(filepath.Join(t.TempDir(), "writes.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	state, err := game.Create(config.Default(), "saved-game", bytes.NewReader(make([]byte, 4096)))
	if err != nil {
		t.Fatal(err)
	}
	bad := game.Clone(state)
	bad.DealSeat = len(bad.Players) + 1
	if err := store.CreateGame(ctx, bad, "invalid-create"); err == nil {
		t.Fatal("invalid create accepted")
	}
	if _, found, err := store.ActiveGame(ctx); err != nil || found {
		t.Fatalf("rejected create left a game: %v %v", found, err)
	}
	if _, found, err := store.Receipt(ctx, state.GameID, "invalid-create"); err != nil || found {
		t.Fatalf("rejected create left a receipt: %v %v", found, err)
	}
	if err := store.CreateGame(ctx, state, "create"); err != nil {
		t.Fatal(err)
	}
	bad.Revision++
	if err := store.CommitGame(ctx, state.Revision, bad, "invalid-commit"); err == nil {
		t.Fatal("invalid commit accepted")
	}
	got, err := store.LoadGame(ctx, state.GameID)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, _ := json.Marshal(state)
	gotJSON, _ := json.Marshal(got)
	if !bytes.Equal(wantJSON, gotJSON) {
		t.Fatal("invalid commit changed state")
	}
	if _, found, err := store.Receipt(ctx, state.GameID, "invalid-commit"); err != nil || found {
		t.Fatalf("rejected commit left a receipt: %v %v", found, err)
	}
}
