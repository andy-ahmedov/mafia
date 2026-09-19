package config

import (
	"fmt"
	"strings"
)

type Issue struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}
type Issues []Issue

func (e Issues) Error() string {
	parts := make([]string, 0, len(e))
	for _, i := range e {
		parts = append(parts, i.Path+": "+i.Message)
	}
	return strings.Join(parts, "; ")
}

func Validate(c GameConfig) Issues {
	var problems Issues
	add := func(path, msg string) { problems = append(problems, Issue{path, msg}) }
	if c.ConfigVersion != 2 {
		add("configVersion", "поддерживается только версия 2")
	}
	if c.RulesVersion != RulesVersion {
		add("rulesVersion", "неизвестная версия правил")
	}
	for _, f := range fields {
		v, err := fieldValue(c, f.Path)
		if err != nil {
			add(f.Path, "неизвестное поле конфигурации")
			continue
		}
		switch f.Kind {
		case "int", "nullableInt":
			if v == nil {
				if f.Kind == "int" {
					add(f.Path, "нужно целое число")
				}
				continue
			}
			value := 0
			switch x := v.(type) {
			case int:
				value = x
			case *int:
				value = *x
			default:
				add(f.Path, "ожидается целое число")
				continue
			}
			if value < f.Min || value > f.Max {
				add(f.Path, fmt.Sprintf("допустимо %d…%d", f.Min, f.Max))
			}
		case "enum":
			value, ok := v.(string)
			if !ok {
				add(f.Path, "ожидается строковое значение")
				continue
			}
			valid := false
			for _, choice := range f.Choices {
				if value == choice.Value {
					valid = true
					break
				}
			}
			if !valid {
				add(f.Path, "недопустимое значение")
			}
		}
	}
	r := c.Roles
	total := r.Civilian + r.Mafia + r.Doctor + r.Detective + r.Kamikaze + r.Maniac + r.Don + r.Immortal
	if total != c.PlayerCount {
		add("roles", fmt.Sprintf("сумма ролей %d должна равняться числу игроков %d", total, c.PlayerCount))
	}
	mafia := r.Mafia + r.Don
	city := r.Civilian + r.Doctor + r.Detective + r.Kamikaze + r.Immortal
	if mafia < 1 {
		add("roles", "нужен хотя бы один участник мафии")
	}
	if city < 1 {
		add("roles", "нужен хотя бы один участник города")
	}
	if r.Maniac == 0 && ((c.Mafia.WinMode == "parity_without_maniac" && mafia >= city) || (c.Mafia.WinMode == "eliminate_others" && city == 0)) {
		add("roles", "начальная позиция уже завершает игру")
	}
	if c.Voting.MinNominations > c.PlayerCount {
		add("voting.minNominations", "не больше числа игроков")
	}
	if c.Defense.Enabled && !c.Defense.BeforeInitialVote && !c.Defense.BeforeRunoff {
		add("defense", "включите хотя бы один момент для оправдания")
	}
	required := map[string]bool{"mafia": true, "doctor": true, "detective": true, "maniac": true, "don": true}
	seen := map[string]bool{}
	for _, role := range c.Night.RoleOrder {
		if !required[role] || seen[role] {
			add("night.roleOrder", "нужна перестановка пяти ночных ролей")
			break
		}
		seen[role] = true
	}
	if len(c.Night.RoleOrder) != 5 || len(seen) != 5 {
		add("night.roleOrder", "укажите все пять ночных ролей по одному разу")
	}
	return problems
}
