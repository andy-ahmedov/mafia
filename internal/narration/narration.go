package narration

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"

	"github.com/andy-ahmedov/mafia/internal/game"
	"github.com/andy-ahmedov/mafia/web"
)

type Clip struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Text       string `json:"text"`
	DurationMS int64  `json:"durationMs"`
}

type Cue struct {
	ID       string `json:"id"`
	WindowID uint64 `json:"windowId"`
	Clips    []Clip `json:"clips"`
}

type resource struct {
	File       string `json:"file"`
	Text       string `json:"text"`
	DurationMS int64  `json:"durationMs"`
	SHA256     string `json:"sha256"`
}

type manifest struct {
	Model      string              `json:"model"`
	Speaker    string              `json:"speaker"`
	SampleRate int                 `json:"sampleRate"`
	Source     string              `json:"source"`
	License    string              `json:"license"`
	Clips      map[string]resource `json:"clips"`
}

type Catalog struct{ clips map[string]Clip }

var clipID = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func Load() (*Catalog, error) {
	data, err := web.Assets.ReadFile("ui/audio/manifest.json")
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.Model != "Silero v5_5_ru" || m.SampleRate != 24000 || len(m.Clips) == 0 {
		return nil, errors.New("некорректный манифест озвучки")
	}
	c := &Catalog{clips: make(map[string]Clip, len(m.Clips))}
	for id, r := range m.Clips {
		if !clipID.MatchString(id) || r.File != id+".wav" || r.Text == "" || r.DurationMS <= 0 {
			return nil, fmt.Errorf("некорректная реплика %q", id)
		}
		content, err := web.Assets.ReadFile("ui/audio/" + r.File)
		if err != nil {
			return nil, fmt.Errorf("нет записи %s: %w", id, err)
		}
		if len(content) < 44 || string(content[:4]) != "RIFF" || string(content[8:12]) != "WAVE" || string(content[36:40]) != "data" ||
			binary.LittleEndian.Uint16(content[20:22]) != 1 || binary.LittleEndian.Uint16(content[22:24]) != 1 ||
			binary.LittleEndian.Uint32(content[24:28]) != 24000 || binary.LittleEndian.Uint16(content[34:36]) != 16 {
			return nil, fmt.Errorf("повреждён WAV %s", id)
		}
		wantBytes := int(binary.LittleEndian.Uint32(content[40:44]))
		if wantBytes == 0 || wantBytes != len(content)-44 || (int64(wantBytes)*1000/48000-r.DurationMS) > 2 || (r.DurationMS-int64(wantBytes)*1000/48000) > 2 {
			return nil, fmt.Errorf("неверная длительность %s", id)
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != r.SHA256 {
			return nil, fmt.Errorf("запись %s не совпадает с манифестом", id)
		}
		c.clips[id] = Clip{ID: id, URL: "/ui/audio/" + r.File, Text: r.Text, DurationMS: r.DurationMS}
	}
	for _, id := range requiredIDs() {
		if _, ok := c.clips[id]; !ok {
			return nil, fmt.Errorf("отсутствует обязательная реплика %s", id)
		}
	}
	return c, nil
}

func requiredIDs() []string {
	ids := []string{
		"sound_check", "game_start", "intro_morning", "mafia_intro", "discussion", "runoff_discussion", "vote_all", "night_sleep",
		"night_mafia", "night_doctor", "night_detective", "night_maniac", "night_don", "night_result",
		"sleep_mafia", "sleep_doctor", "sleep_detective", "sleep_maniac", "sleep_don", "morning",
		"no_elimination", "outcome_city", "outcome_mafia", "outcome_maniac", "outcome_draw_all_dead",
		"eliminated_many_intro", "eliminated_many_end",
		"outcome_draw_max_days", "next_phase", "technical_pause", "technical_resume",
	}
	ids = append(ids, "time_limit", "next_nominations", "next_vote", "next_defense", "next_night", "next_runoff", "next_runoff_defense")
	for n := 1; n <= 59; n++ {
		ids = append(ids, fmt.Sprintf("seconds_%d", n))
	}
	for n := 1; n <= 30; n++ {
		ids = append(ids, fmt.Sprintf("minutes_%d", n))
	}
	for seat := 1; seat <= 15; seat++ {
		for _, prefix := range []string{"number", "speech", "nomination", "defense", "vote", "farewell", "kamikaze", "eliminated", "vote_timeout", "vote_pass", "nomination_timeout", "nomination_pass", "no_target"} {
			ids = append(ids, fmt.Sprintf("%s_%d", prefix, seat))
		}
	}
	return ids
}

func (c *Catalog) clip(id string) (Clip, error) {
	clip, ok := c.clips[id]
	if !ok {
		return Clip{}, fmt.Errorf("неизвестная реплика %s", id)
	}
	return clip, nil
}

func (c *Catalog) Standalone(id string) (Clip, error) { return c.clip(id) }

func (c *Catalog) ForState(s game.State) (*Cue, error) {
	w := s.Current()
	if s.Execution != "RUNNING" || w == nil || w.Status != "announcing" {
		return nil, nil
	}
	ids, err := cueIDs(s, w)
	if err != nil {
		return nil, err
	}
	cue := &Cue{ID: w.CueID, WindowID: w.ID, Clips: make([]Clip, 0, len(ids))}
	for _, id := range ids {
		clip, err := c.clip(id)
		if err != nil {
			return nil, err
		}
		cue.Clips = append(cue.Clips, clip)
	}
	return cue, nil
}

func cueIDs(s game.State, w *game.Window) ([]string, error) {
	numbered := func(prefix string) ([]string, error) {
		if w.Actor < 1 || w.Actor > len(s.Players) {
			return nil, fmt.Errorf("нет номера для %s", w.Kind)
		}
		return []string{fmt.Sprintf("%s_%d", prefix, w.Actor)}, nil
	}
	timed := func(ids []string, err error) ([]string, error) {
		if err != nil {
			return nil, err
		}
		seconds := (w.RemainingMS + 999) / 1000
		if seconds <= 0 {
			return ids, nil
		}
		if seconds > 1800 {
			return nil, fmt.Errorf("duration outside voice catalog: %d", seconds)
		}
		ids = append(ids, "time_limit")
		if seconds >= 60 {
			ids = append(ids, fmt.Sprintf("minutes_%d", seconds/60))
		}
		if seconds%60 != 0 {
			ids = append(ids, fmt.Sprintf("seconds_%d", seconds%60))
		}
		return ids, nil
	}
	eliminations := func(prefix []string) []string {
		if len(s.BlockDeaths) == 0 {
			return append(prefix, "no_elimination")
		}
		if len(s.BlockDeaths) > 1 {
			prefix = append(prefix, "eliminated_many_intro")
			for _, seat := range s.BlockDeaths {
				prefix = append(prefix, fmt.Sprintf("number_%d", seat))
			}
			return append(prefix, "eliminated_many_end")
		}
		for _, seat := range s.BlockDeaths {
			prefix = append(prefix, fmt.Sprintf("eliminated_%d", seat))
		}
		return prefix
	}
	switch w.Kind {
	case "game_start", "intro_morning":
		return []string{w.Kind}, nil
	case "intro":
		return []string{"mafia_intro"}, nil
	case "speech", "defense", "farewell", "kamikaze":
		return numbered(w.Kind)
	case "nomination":
		return timed(numbered(w.Kind))
	case "discussion":
		ids, err := timed([]string{"discussion"}, nil)
		next := "next_night"
		if s.Day > 1 || s.Config.Day.VoteOnFirstDay {
			if s.Config.Voting.CandidateSource == "nominations" {
				next = "next_nominations"
			} else if s.Config.Defense.Enabled && s.Config.Defense.BeforeInitialVote {
				next = "next_defense"
			} else {
				next = "next_vote"
			}
		}
		return append(ids, next), err
	case "runoff_discussion":
		ids, err := timed([]string{"runoff_discussion"}, nil)
		next := "next_runoff"
		if s.Config.Defense.Enabled && s.Config.Defense.BeforeRunoff {
			next = "next_runoff_defense"
		}
		return append(ids, next), err
	case "vote":
		if w.Actor == 0 {
			return timed([]string{"vote_all"}, nil)
		}
		return timed(numbered("vote"))
	case "vote_feedback", "nomination_feedback":
		prefix := "vote"
		if w.Kind == "nomination_feedback" {
			prefix = "nomination"
		}
		seats := []int{}
		for seat := range w.Decisions {
			seats = append(seats, seat)
		}
		sort.Ints(seats)
		ids := []string{}
		for _, seat := range seats {
			switch w.Decisions[seat].Reason {
			case "pass":
				ids = append(ids, fmt.Sprintf("%s_pass_%d", prefix, seat))
			case "timeout_no_vote":
				ids = append(ids, fmt.Sprintf("%s_timeout_%d", prefix, seat))
			case "no_legal_target":
				ids = append(ids, fmt.Sprintf("no_target_%d", seat))
			}
		}
		if len(ids) == 0 {
			return nil, errors.New("empty choice feedback")
		}
		return ids, nil
	case "day_result":
		return eliminations(nil), nil
	case "night_sleep":
		return []string{"night_sleep"}, nil
	case "night_action":
		return []string{"night_" + w.Role}, nil
	case "night_result":
		return []string{"night_result"}, nil
	case "role_sleep":
		return []string{"sleep_" + w.Role}, nil
	case "morning_result":
		return eliminations([]string{"morning"}), nil
	case "outcome":
		if s.Outcome == "" {
			return []string{"next_phase"}, nil
		}
		return []string{"outcome_" + s.Outcome}, nil
	default:
		return nil, fmt.Errorf("нет сценария для окна %s", w.Kind)
	}
}
