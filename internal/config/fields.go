package config

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}
type Field struct {
	Path    string   `json:"path"`
	Label   string   `json:"label"`
	Section string   `json:"section"`
	Kind    string   `json:"kind"`
	Min     int      `json:"min,omitempty"`
	Max     int      `json:"max,omitempty"`
	Choices []Choice `json:"choices,omitempty"`
	Help    string   `json:"help,omitempty"`
}

func b(section, path, label string) Field {
	return Field{Section: section, Path: path, Label: label, Kind: "bool"}
}
func n(section, path, label string, min, max int) Field {
	return Field{Section: section, Path: path, Label: label, Kind: "int", Min: min, Max: max}
}
func nullable(section, path, label string, min, max int) Field {
	return Field{Section: section, Path: path, Label: label, Kind: "nullableInt", Min: min, Max: max}
}
func e(section, path, label string, values ...string) Field {
	f := Field{Section: section, Path: path, Label: label, Kind: "enum"}
	for _, v := range values {
		translated := choiceLabels[v]
		if translated == "" {
			translated = v
		}
		f.Choices = append(f.Choices, Choice{Value: v, Label: translated})
	}
	return f
}

var choiceLabels = map[string]string{
	"day": "День", "night": "Ночь", "seat_ascending": "По номерам мест", "rotate_daily": "Менять начало круга каждый день",
	"all_alive": "Все живые", "nominations": "Выдвижение", "sequential": "По очереди", "simultaneous": "Одновременно",
	"plurality": "По числу голосов", "absolute_majority": "Абсолютное большинство", "no_elimination": "Никто не выбывает", "eliminate_tied": "Выбывают лидеры",
	"unanimous": "Единогласно", "parity_without_maniac": "Паритет после смерти маньяка", "eliminate_others": "Устранить всех остальных",
	"all_attacks": "Все атаки", "one_attack": "Одна атака", "mafia_only": "Только мафия", "faction": "Сторона игрока",
	"day_vote": "После дневного голосования", "any_death": "После любой игровой смерти", "last_alive": "Последний живой", "last_two": "Последние двое",
	"all_night_attacks": "Все ночные атаки",
}

var fields = []Field{
	n("Основное", "playerCount", "Число игроков", 5, 15),
	e("Основное", "start.firstPhase", "Первая боевая фаза", "day", "night"),
	b("Основное", "start.mafiaIntroduction", "Знакомство мафии"),
	b("Основное", "revealRoleOnDeath", "Раскрывать роль после смерти"),
	n("Основное", "maxDays", "Максимум дней", 1, 100),
	n("Роли", "roles.civilian", "Обычные мирные", 0, 15),
	n("Роли", "roles.mafia", "Обычные мафиози", 0, 15),
	n("Роли", "roles.doctor", "Доктор", 0, 1),
	n("Роли", "roles.detective", "Комиссар", 0, 1),
	n("Роли", "roles.kamikaze", "Камикадзе", 0, 1),
	n("Роли", "roles.maniac", "Маньяк", 0, 1),
	n("Роли", "roles.don", "Дон", 0, 1),
	n("Роли", "roles.immortal", "Бессмертный", 0, 1),
	b("Речи и голосование", "day.speechesEnabled", "Индивидуальные речи"),
	b("Речи и голосование", "day.discussionEnabled", "Общее обсуждение"),
	e("Речи и голосование", "day.order", "Порядок выступлений", "seat_ascending", "rotate_daily"),
	b("Речи и голосование", "day.speakerMayFinishEarly", "Говорящий может завершить речь"),
	b("Речи и голосование", "day.voteOnFirstDay", "Голосование в первый день"),
	b("Речи и голосование", "defense.enabled", "Оправдательные речи"),
	b("Речи и голосование", "defense.beforeInitialVote", "Оправдания перед первым голосованием"),
	b("Речи и голосование", "defense.beforeRunoff", "Оправдания перед переголосованием"),
	b("Речи и голосование", "farewell.enabled", "Последнее слово"),
	b("Речи и голосование", "farewell.afterDay", "Последнее слово после дня"),
	b("Речи и голосование", "farewell.afterNight", "Последнее слово после ночи"),
	e("Речи и голосование", "voting.candidateSource", "Кандидаты", "all_alive", "nominations"),
	n("Речи и голосование", "voting.minNominations", "Минимум выдвижений", 1, 15),
	b("Речи и голосование", "voting.allowSelfNomination", "Разрешить самовыдвижение"),
	e("Речи и голосование", "voting.inputMode", "Режим голосования", "sequential", "simultaneous"),
	b("Речи и голосование", "voting.allowSelfVote", "Разрешить голос за себя"),
	b("Речи и голосование", "voting.allowAbstain", "Разрешить пропуск голоса"),
	b("Речи и голосование", "voting.candidatesMayVote", "Кандидаты голосуют"),
	e("Речи и голосование", "voting.threshold", "Порог исключения", "plurality", "absolute_majority"),
	n("Речи и голосование", "voting.maxRunoffs", "Дополнительные круги", 0, 3),
	b("Речи и голосование", "voting.runoffDiscussionEnabled", "Обсуждение перед переголосованием"),
	e("Речи и голосование", "voting.finalTie", "Окончательная ничья", "no_elimination", "eliminate_tied"),
	{Section: "Дополнительные правила", Path: "night.roleOrder", Label: "Порядок ночных ролей", Kind: "order", Help: "Выберите пять разных ролей; отсутствующие роли будут исключены из плана ночи."},
	b("Дополнительные правила", "night.allowPass", "Разрешить пропуск ночью"),
	e("Дополнительные правила", "mafia.decision", "Решение мафии", "plurality", "unanimous"),
	b("Дополнительные правила", "mafia.donBreaksTie", "Дон разрешает ничью голосов мафии"),
	e("Дополнительные правила", "mafia.winMode", "Победа мафии", "parity_without_maniac", "eliminate_others"),
	nullable("Дополнительные правила", "doctor.selfHealLimit", "Лимит самолечений (пусто = без лимита)", 0, 15),
	b("Дополнительные правила", "doctor.allowConsecutiveTarget", "Доктор может повторить цель"),
	e("Дополнительные правила", "doctor.protection", "Защита доктора", "all_attacks", "one_attack"),
	e("Дополнительные правила", "detective.resultMode", "Результат комиссара", "mafia_only", "faction"),
	e("Дополнительные правила", "kamikaze.trigger", "Условие камикадзе", "day_vote", "any_death"),
	b("Дополнительные правила", "kamikaze.piercesImmortal", "Камикадзе пробивает бессмертного"),
	e("Дополнительные правила", "maniac.winMode", "Победа маньяка", "last_alive", "last_two"),
	b("Дополнительные правила", "don.checkEnabled", "Проверка дона"),
	b("Дополнительные правила", "don.hiddenFromDetective", "Дон скрыт от комиссара"),
	e("Дополнительные правила", "immortal.scope", "Защита бессмертного", "all_night_attacks", "mafia_only"),
	nullable("Дополнительные правила", "immortal.charges", "Заряды бессмертного (пусто = без лимита)", 1, 15),
	n("Таймеры", "timers.roleCardAutoHideSec", "Автоскрытие карточки, с", 5, 120),
	n("Таймеры", "timers.sleepSec", "Засыпание, с", 1, 30),
	n("Таймеры", "timers.mafiaIntroductionSec", "Знакомство мафии, с", 5, 120),
	n("Таймеры", "timers.roleSleepSec", "Засыпание роли, с", 1, 30),
	n("Таймеры", "timers.daySpeechSec", "Индивидуальная речь, с", 5, 300),
	n("Таймеры", "timers.discussionSec", "Обсуждение дня, с", 15, 1800),
	n("Таймеры", "timers.nominationSec", "Выдвижение, с", 5, 120),
	n("Таймеры", "timers.defenseSec", "Оправдание, с", 5, 300),
	n("Таймеры", "timers.runoffDefenseSec", "Оправдание перед переголосованием, с", 5, 300),
	n("Таймеры", "timers.votePerPlayerSec", "Голос одного игрока, с", 5, 120),
	n("Таймеры", "timers.voteSimultaneousSec", "Общее голосование, с", 5, 180),
	n("Таймеры", "timers.runoffDiscussionSec", "Обсуждение переголосования, с", 5, 300),
	n("Таймеры", "timers.farewellSec", "Последнее слово, с", 5, 300),
	n("Таймеры", "timers.mafiaActionSec", "Решение мафии, с", 5, 180),
	n("Таймеры", "timers.doctorActionSec", "Действие доктора, с", 5, 180),
	n("Таймеры", "timers.detectiveActionSec", "Проверка комиссара, с", 5, 180),
	n("Таймеры", "timers.detectiveResultSec", "Результат комиссара, с", 3, 60),
	n("Таймеры", "timers.maniacActionSec", "Действие маньяка, с", 5, 180),
	n("Таймеры", "timers.donActionSec", "Проверка дона, с", 5, 180),
	n("Таймеры", "timers.donResultSec", "Результат дона, с", 3, 60),
	n("Таймеры", "timers.kamikazeActionSec", "Действие камикадзе, с", 5, 180),
	n("Таймеры", "timers.publicResultSec", "Чтение результата, с", 1, 60),
}

func Fields() []Field { return append([]Field(nil), fields...) }

func fieldValue(c GameConfig, path string) (any, error) {
	v := reflect.ValueOf(c)
	for _, part := range strings.Split(path, ".") {
		if v.Kind() != reflect.Struct {
			return nil, fmt.Errorf("invalid config path %s", path)
		}
		found := false
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			if strings.Split(field.Tag.Get("json"), ",")[0] == part {
				v = v.Field(i)
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("unknown config path %s", path)
		}
	}
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return nil, nil
	}
	return v.Interface(), nil
}

func JSON(c GameConfig) json.RawMessage { raw, _ := json.Marshal(c); return raw }
