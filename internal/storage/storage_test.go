package storage

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/andy-ahmedov/mafia/internal/config"
	"github.com/andy-ahmedov/mafia/internal/input"
)

func TestSettingsSurviveRestartAndCorruptionIsNotReset(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Default()
	c.Day.SpeechesEnabled = true
	if err := s.SaveConfig(ctx, c); err != nil {
		t.Fatal(err)
	}
	if err := s.SavePreset(ctx, "семейная", c); err != nil {
		t.Fatal(err)
	}
	p := input.Profile{ID: "sim:gamepad", Descriptor: "sim:gamepad", Mode: "four", Mapping: map[string]string{"B1": "PREV", "B2": "NEXT", "B3": "CANCEL", "B4": "CONFIRM"}}
	if err := s.SaveProfile(ctx, p); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	got, err := s.LoadConfig(ctx)
	if err != nil || !reflect.DeepEqual(got, c) {
		t.Fatalf("config: %v %v", got, err)
	}
	presets, err := s.ListPresets(ctx)
	if err != nil || !reflect.DeepEqual(presets["семейная"], c) {
		t.Fatalf("preset: %v %v", presets, err)
	}
	profiles, err := s.ListProfiles(ctx)
	if err != nil || !reflect.DeepEqual(profiles[p.ID], p) {
		t.Fatalf("profile: %v %v", profiles, err)
	}
	if _, err := s.db.Exec("UPDATE settings SET value='broken' WHERE key='current-config'"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.LoadConfig(ctx); err == nil {
		t.Fatal("corrupt saved settings silently reset")
	}
}
