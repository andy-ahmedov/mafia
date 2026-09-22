package storage

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/andy-ahmedov/mafia/internal/config"
)

func TestSettingsCommandTransactionRollbackAndRetry(t *testing.T) {
	for _, preset := range []bool{false, true} {
		for _, failure := range []string{"setting", "receipt"} {
			name := failure
			if preset {
				name += "-preset"
			}
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				store, err := Open(filepath.Join(t.TempDir(), "settings.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				initial, next := config.Default(), config.Default()
				next.MaxDays++
				if err := store.SaveConfig(ctx, initial); err != nil {
					t.Fatal(err)
				}
				if err := store.SavePreset(ctx, "custom", initial); err != nil {
					t.Fatal(err)
				}
				save := func(id string, c config.GameConfig) (bool, error) {
					if preset {
						return store.SavePresetCommand(ctx, id, "custom", c)
					}
					return store.SaveConfigCommand(ctx, id, c)
				}
				table := "settings"
				if failure == "receipt" {
					table = "settings_command_receipts"
				}
				// Failing the receipt insert tests rollback AFTER the setting was updated.
				if _, err := store.db.Exec("CREATE TRIGGER reject_write BEFORE INSERT ON " + table + " BEGIN SELECT RAISE(ABORT,'injected write failure'); END"); err != nil {
					t.Fatal(err)
				}
				if applied, err := save("retryable-command", next); err == nil || applied {
					t.Fatalf("failed write acknowledged: %v %v", applied, err)
				}
				found, err := store.SettingsCommandApplied(ctx, "retryable-command")
				if err != nil || found {
					t.Fatalf("failed write left receipt: %v %v", found, err)
				}
				check := func(want config.GameConfig) {
					t.Helper()
					got, err := store.LoadConfig(ctx)
					if preset {
						presets, presetErr := store.ListPresets(ctx)
						got, err = presets["custom"], presetErr
					}
					if err != nil || !reflect.DeepEqual(got, want) {
						t.Fatalf("stored setting changed: maxDays=%d, want=%d, err=%v", got.MaxDays, want.MaxDays, err)
					}
				}
				check(initial)
				if _, err := store.db.Exec("DROP TRIGGER reject_write"); err != nil {
					t.Fatal(err)
				}
				if applied, err := save("retryable-command", next); err != nil || !applied {
					t.Fatalf("retry: %v %v", applied, err)
				}
				check(next)
				// A conflicting old payload cannot run again, even through the storage API.
				if applied, err := save("retryable-command", initial); err != nil || applied {
					t.Fatalf("duplicate: %v %v", applied, err)
				}
				check(next)
			})
		}
	}
}

func TestInvalidSettingsCommandDoesNotReserveID(t *testing.T) {
	ctx := context.Background()
	store, err := Open(filepath.Join(t.TempDir(), "settings.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	invalid := config.Default()
	invalid.MaxDays = 0
	if applied, err := store.SaveConfigCommand(ctx, "fix-and-retry", invalid); err == nil || applied {
		t.Fatal("invalid config accepted")
	}
	if found, err := store.SettingsCommandApplied(ctx, "fix-and-retry"); err != nil || found {
		t.Fatalf("invalid config left receipt: %v %v", found, err)
	}
	if applied, err := store.SaveConfigCommand(ctx, "fix-and-retry", config.Default()); err != nil || !applied {
		t.Fatalf("corrected config failed: %v %v", applied, err)
	}
}
