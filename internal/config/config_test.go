package config

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestDefaultsPresetsAndSpecExample(t *testing.T) {
	for name, c := range Presets() {
		if problems := Validate(c); len(problems) > 0 {
			t.Errorf("preset %s: %v", name, problems)
		}
	}
	if !reflect.DeepEqual(Default(), Presets()["Домашняя, 7"]) {
		t.Fatal("default differs from seven-player preset")
	}
	text, err := os.ReadFile("../../docs/mafia_host_mvp_spec.md")
	if err != nil {
		t.Fatal(err)
	}
	start := strings.Index(string(text), "## 19. Пример конфигурации")
	if start < 0 {
		t.Fatal("spec example section not found")
	}
	chunk := string(text[start:])
	open := strings.Index(chunk, "```json\n")
	if open < 0 {
		t.Fatal("spec JSON not found")
	}
	chunk = chunk[open+len("```json\n"):]
	end := strings.Index(chunk, "\n```")
	if end < 0 {
		t.Fatal("spec JSON end not found")
	}
	c, err := Decode([]byte(chunk[:end]))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, Default()) {
		t.Fatal("defaults differ from spec example")
	}
}

func TestValidCountsFiveToFifteen(t *testing.T) {
	for count := 5; count <= 15; count++ {
		c := Default()
		c.PlayerCount = count
		c.Roles = Roles{Civilian: count - 1, Mafia: 1}
		if p := Validate(c); len(p) > 0 {
			t.Errorf("%d: %v", count, p)
		}
	}
}

func TestValidationRejectsInvalidComposition(t *testing.T) {
	tests := []struct {
		name   string
		change func(*GameConfig)
	}{
		{"too few players", func(c *GameConfig) { c.PlayerCount = 4 }},
		{"too many players", func(c *GameConfig) { c.PlayerCount = 16 }},
		{"wrong sum", func(c *GameConfig) { c.Roles.Civilian-- }},
		{"two detectives", func(c *GameConfig) { c.Roles.Detective = 2; c.Roles.Civilian-- }},
		{"no mafia", func(c *GameConfig) { c.Roles.Mafia = 0; c.Roles.Civilian += 2 }},
		{"terminal parity", func(c *GameConfig) { c.Roles = Roles{Civilian: 3, Mafia: 4} }},
		{"defense without slot", func(c *GameConfig) { c.Defense.BeforeInitialVote = false; c.Defense.BeforeRunoff = false }},
		{"duplicate night role", func(c *GameConfig) { c.Night.RoleOrder[1] = "mafia" }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := Default()
			c.Night.RoleOrder = append([]string(nil), c.Night.RoleOrder...)
			tt.change(&c)
			if len(Validate(c)) == 0 {
				t.Fatal("invalid config accepted")
			}
		})
	}
}

func TestStrictImportAndAllTimerRanges(t *testing.T) {
	base := JSON(Default())
	if c, err := Decode(base); err != nil || !reflect.DeepEqual(c, Default()) {
		t.Fatalf("round trip: %v", err)
	}
	var data map[string]any
	if err := json.Unmarshal(base, &data); err != nil {
		t.Fatal(err)
	}
	data["unknown"] = true
	raw, _ := json.Marshal(data)
	if _, err := Decode(raw); err == nil {
		t.Fatal("unknown field accepted")
	}
	delete(data, "unknown")
	delete(data, "revealRoleOnDeath")
	raw, _ = json.Marshal(data)
	if _, err := Decode(raw); err == nil {
		t.Fatal("missing boolean accepted")
	}
	data["revealRoleOnDeath"] = nil
	raw, _ = json.Marshal(data)
	if _, err := Decode(raw); err == nil {
		t.Fatal("null boolean accepted")
	}
	data["revealRoleOnDeath"] = false
	data["configVersion"] = 3.0
	raw, _ = json.Marshal(data)
	if _, err := Decode(raw); err == nil {
		t.Fatal("unknown version accepted")
	}
	data["configVersion"] = 2.0
	duplicate := bytes.Replace(base, []byte(`"playerCount":7`), []byte(`"playerCount":7,"playerCount":8`), 1)
	if _, err := Decode(duplicate); err == nil {
		t.Fatal("duplicate key accepted")
	}
	count := 0
	for _, field := range Fields() {
		if !strings.HasPrefix(field.Path, "timers.") {
			continue
		}
		count++
		key := strings.TrimPrefix(field.Path, "timers.")
		timers := data["timers"].(map[string]any)
		old := timers[key]
		for _, bad := range []int{field.Min - 1, field.Max + 1} {
			timers[key] = bad
			raw, _ = json.Marshal(data)
			if _, err := Decode(raw); err == nil {
				t.Errorf("%s accepted %d", key, bad)
			}
		}
		timers[key] = old
	}
	if count != 22 {
		t.Fatalf("expected 22 timers, got %d", count)
	}
}

func TestNullableNumbersKeepNullDistinctFromZero(t *testing.T) {
	c := Default()
	zero := 0
	c.Doctor.SelfHealLimit = &zero
	if _, err := Decode(JSON(c)); err != nil {
		t.Fatal(err)
	}
	c.Immortal.Charges = &zero
	if len(Validate(c)) == 0 {
		t.Fatal("zero immortal charges accepted")
	}
}
