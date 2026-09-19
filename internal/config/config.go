package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const RulesVersion = "home-configurable-v2"

type Roles struct {
	Civilian  int `json:"civilian"`
	Mafia     int `json:"mafia"`
	Doctor    int `json:"doctor"`
	Detective int `json:"detective"`
	Kamikaze  int `json:"kamikaze"`
	Maniac    int `json:"maniac"`
	Don       int `json:"don"`
	Immortal  int `json:"immortal"`
}

type Start struct {
	FirstPhase        string `json:"firstPhase"`
	MafiaIntroduction bool   `json:"mafiaIntroduction"`
}
type Day struct {
	SpeechesEnabled       bool   `json:"speechesEnabled"`
	DiscussionEnabled     bool   `json:"discussionEnabled"`
	Order                 string `json:"order"`
	SpeakerMayFinishEarly bool   `json:"speakerMayFinishEarly"`
	VoteOnFirstDay        bool   `json:"voteOnFirstDay"`
}
type Defense struct {
	Enabled           bool `json:"enabled"`
	BeforeInitialVote bool `json:"beforeInitialVote"`
	BeforeRunoff      bool `json:"beforeRunoff"`
}
type Farewell struct {
	Enabled    bool `json:"enabled"`
	AfterDay   bool `json:"afterDay"`
	AfterNight bool `json:"afterNight"`
}
type Voting struct {
	CandidateSource         string `json:"candidateSource"`
	MinNominations          int    `json:"minNominations"`
	AllowSelfNomination     bool   `json:"allowSelfNomination"`
	InputMode               string `json:"inputMode"`
	AllowSelfVote           bool   `json:"allowSelfVote"`
	AllowAbstain            bool   `json:"allowAbstain"`
	CandidatesMayVote       bool   `json:"candidatesMayVote"`
	Threshold               string `json:"threshold"`
	MaxRunoffs              int    `json:"maxRunoffs"`
	RunoffDiscussionEnabled bool   `json:"runoffDiscussionEnabled"`
	FinalTie                string `json:"finalTie"`
}
type Night struct {
	RoleOrder []string `json:"roleOrder"`
	AllowPass bool     `json:"allowPass"`
}
type Mafia struct {
	Decision     string `json:"decision"`
	DonBreaksTie bool   `json:"donBreaksTie"`
	WinMode      string `json:"winMode"`
}
type Doctor struct {
	SelfHealLimit          *int   `json:"selfHealLimit"`
	AllowConsecutiveTarget bool   `json:"allowConsecutiveTarget"`
	Protection             string `json:"protection"`
}
type Detective struct {
	ResultMode string `json:"resultMode"`
}
type Kamikaze struct {
	Trigger         string `json:"trigger"`
	PiercesImmortal bool   `json:"piercesImmortal"`
}
type Maniac struct {
	WinMode string `json:"winMode"`
}
type Don struct {
	CheckEnabled        bool `json:"checkEnabled"`
	HiddenFromDetective bool `json:"hiddenFromDetective"`
}
type Immortal struct {
	Scope   string `json:"scope"`
	Charges *int   `json:"charges"`
}

type Timers struct {
	RoleCardAutoHideSec  int `json:"roleCardAutoHideSec"`
	SleepSec             int `json:"sleepSec"`
	MafiaIntroductionSec int `json:"mafiaIntroductionSec"`
	RoleSleepSec         int `json:"roleSleepSec"`
	DaySpeechSec         int `json:"daySpeechSec"`
	DiscussionSec        int `json:"discussionSec"`
	NominationSec        int `json:"nominationSec"`
	DefenseSec           int `json:"defenseSec"`
	RunoffDefenseSec     int `json:"runoffDefenseSec"`
	VotePerPlayerSec     int `json:"votePerPlayerSec"`
	VoteSimultaneousSec  int `json:"voteSimultaneousSec"`
	RunoffDiscussionSec  int `json:"runoffDiscussionSec"`
	FarewellSec          int `json:"farewellSec"`
	MafiaActionSec       int `json:"mafiaActionSec"`
	DoctorActionSec      int `json:"doctorActionSec"`
	DetectiveActionSec   int `json:"detectiveActionSec"`
	DetectiveResultSec   int `json:"detectiveResultSec"`
	ManiacActionSec      int `json:"maniacActionSec"`
	DonActionSec         int `json:"donActionSec"`
	DonResultSec         int `json:"donResultSec"`
	KamikazeActionSec    int `json:"kamikazeActionSec"`
	PublicResultSec      int `json:"publicResultSec"`
}

type GameConfig struct {
	ConfigVersion     int       `json:"configVersion"`
	RulesVersion      string    `json:"rulesVersion"`
	PlayerCount       int       `json:"playerCount"`
	Roles             Roles     `json:"roles"`
	Start             Start     `json:"start"`
	Day               Day       `json:"day"`
	Defense           Defense   `json:"defense"`
	Farewell          Farewell  `json:"farewell"`
	RevealRoleOnDeath bool      `json:"revealRoleOnDeath"`
	MaxDays           int       `json:"maxDays"`
	Voting            Voting    `json:"voting"`
	Night             Night     `json:"night"`
	Mafia             Mafia     `json:"mafia"`
	Doctor            Doctor    `json:"doctor"`
	Detective         Detective `json:"detective"`
	Kamikaze          Kamikaze  `json:"kamikaze"`
	Maniac            Maniac    `json:"maniac"`
	Don               Don       `json:"don"`
	Immortal          Immortal  `json:"immortal"`
	Timers            Timers    `json:"timers"`
}

func Default() GameConfig {
	return GameConfig{
		ConfigVersion: 2, RulesVersion: RulesVersion, PlayerCount: 7,
		Roles:     Roles{Civilian: 3, Mafia: 2, Doctor: 1, Detective: 1},
		Start:     Start{FirstPhase: "day", MafiaIntroduction: true},
		Day:       Day{Order: "rotate_daily", DiscussionEnabled: true, SpeakerMayFinishEarly: true, VoteOnFirstDay: true},
		Defense:   Defense{Enabled: true, BeforeInitialVote: true, BeforeRunoff: true},
		Farewell:  Farewell{AfterDay: true, AfterNight: true},
		MaxDays:   20,
		Voting:    Voting{CandidateSource: "nominations", MinNominations: 1, InputMode: "sequential", AllowSelfNomination: true, AllowAbstain: true, CandidatesMayVote: true, Threshold: "plurality", MaxRunoffs: 1, FinalTie: "no_elimination"},
		Night:     Night{RoleOrder: []string{"mafia", "doctor", "detective", "maniac", "don"}, AllowPass: true},
		Mafia:     Mafia{Decision: "plurality", DonBreaksTie: true, WinMode: "parity_without_maniac"},
		Doctor:    Doctor{Protection: "all_attacks"},
		Detective: Detective{ResultMode: "mafia_only"},
		Kamikaze:  Kamikaze{Trigger: "any_death", PiercesImmortal: true},
		Maniac:    Maniac{WinMode: "last_alive"},
		Don:       Don{CheckEnabled: true},
		Immortal:  Immortal{Scope: "all_night_attacks"},
		Timers:    Timers{15, 5, 20, 5, 45, 180, 15, 30, 20, 15, 30, 30, 20, 30, 20, 20, 8, 20, 20, 8, 20, 5},
	}
}

// Decode rejects unknown keys and trailing JSON; zero values are never filled from defaults.
func Decode(data []byte) (GameConfig, error) {
	var c GameConfig
	if err := rejectDuplicateKeys(data); err != nil {
		return c, err
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return c, err
	}
	var missing Issues
	for _, f := range fields {
		value, ok := rawField(raw, f.Path)
		if !ok {
			missing = append(missing, Issue{Path: f.Path, Message: "обязательное поле отсутствует"})
		}
		if ok && string(value) == "null" && f.Kind != "nullableInt" {
			missing = append(missing, Issue{Path: f.Path, Message: "null здесь недопустим"})
		}
	}
	for _, path := range []string{"configVersion", "rulesVersion"} {
		if value, ok := rawField(raw, path); !ok || string(value) == "null" {
			missing = append(missing, Issue{Path: path, Message: "обязательное поле отсутствует"})
		}
	}
	if len(missing) > 0 {
		return c, missing
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	var rest any
	if err := d.Decode(&rest); !errors.Is(err, io.EOF) {
		return c, fmt.Errorf("после конфигурации есть лишние данные")
	}
	if issues := Validate(c); len(issues) != 0 {
		return c, Issues(issues)
	}
	return c, nil
}

func rejectDuplicateKeys(data []byte) error {
	d := json.NewDecoder(bytes.NewReader(data))
	var walk func() error
	walk = func() error {
		token, err := d.Token()
		if err != nil {
			return err
		}
		open, ok := token.(json.Delim)
		if !ok {
			return nil
		}
		switch open {
		case '{':
			seen := map[string]bool{}
			for d.More() {
				keyToken, err := d.Token()
				if err != nil {
					return err
				}
				key, ok := keyToken.(string)
				if !ok {
					return fmt.Errorf("неверный ключ JSON")
				}
				if seen[key] {
					return fmt.Errorf("повторён ключ JSON %q", key)
				}
				seen[key] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = d.Token()
			return err
		case '[':
			for d.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = d.Token()
			return err
		default:
			return fmt.Errorf("неверный JSON")
		}
	}
	return walk()
}

func rawField(root map[string]json.RawMessage, path string) (json.RawMessage, bool) {
	parts := strings.Split(path, ".")
	current := root
	for i, part := range parts {
		value, ok := current[part]
		if !ok {
			return nil, false
		}
		if i == len(parts)-1 {
			return value, true
		}
		var next map[string]json.RawMessage
		if err := json.Unmarshal(value, &next); err != nil {
			return nil, false
		}
		current = next
	}
	return nil, false
}

func Presets() map[string]GameConfig {
	base := Default()
	five := base
	five.PlayerCount = 5
	five.Roles = Roles{Civilian: 2, Mafia: 1, Doctor: 1, Detective: 1}
	seven := base
	ten := base
	ten.PlayerCount = 10
	ten.Roles = Roles{Civilian: 5, Mafia: 2, Doctor: 1, Detective: 1, Don: 1}
	fifteen := base
	fifteen.PlayerCount = 15
	fifteen.Roles = Roles{Civilian: 6, Mafia: 3, Doctor: 1, Detective: 1, Kamikaze: 1, Maniac: 1, Don: 1, Immortal: 1}
	return map[string]GameConfig{"Домашняя, 5": five, "Домашняя, 7": seven, "Расширенная, 10": ten, "Все роли, 15": fifteen}
}
