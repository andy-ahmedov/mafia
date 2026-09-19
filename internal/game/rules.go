package game

import "sort"

func faction(role string) string {
	switch role {
	case "mafia", "don":
		return "mafia"
	case "maniac":
		return "maniac"
	default:
		return "city"
	}
}

func (s State) alive() []int {
	out := []int{}
	for _, p := range s.Players {
		if p.Alive {
			out = append(out, p.Seat)
		}
	}
	return out
}

func (s State) player(seat int) *Player {
	if seat < 1 || seat > len(s.Players) {
		return nil
	}
	p := s.Players[seat-1]
	return &p
}

func (s State) roleSeat(role string, onlyAlive bool) int {
	for _, p := range s.Players {
		if p.Role == role && (!onlyAlive || p.Alive) {
			return p.Seat
		}
	}
	return 0
}

func ordered(alive []int, day, total int, rotate bool) []int {
	out := append([]int(nil), alive...)
	if !rotate || len(out) == 0 {
		return out
	}
	base := 1 + (day-1)%total
	sort.Slice(out, func(i, j int) bool { return (out[i]-base+total)%total < (out[j]-base+total)%total })
	return out
}

type VoteResult struct {
	Leaders []int
	Deaths  []int
	Tie     bool
}

func ResolveVote(candidates, voters []int, decisions map[int]Decision, threshold, finalTie string, final bool) VoteResult {
	counts := map[int]int{}
	allowed := map[int]bool{}
	for _, c := range candidates {
		allowed[c] = true
	}
	for _, v := range voters {
		d, ok := decisions[v]
		if ok && d.Reason == "confirmed" && allowed[d.Target] {
			counts[d.Target]++
		}
	}
	maximum := 0
	for _, n := range counts {
		if n > maximum {
			maximum = n
		}
	}
	if maximum == 0 {
		return VoteResult{}
	}
	r := VoteResult{}
	for _, c := range candidates {
		if counts[c] == maximum {
			r.Leaders = append(r.Leaders, c)
		}
	}
	sort.Ints(r.Leaders)
	r.Tie = len(r.Leaders) > 1
	if threshold == "absolute_majority" && maximum <= len(voters)/2 {
		if !r.Tie {
			return r
		}
		if final {
			return r
		}
		return r
	}
	if len(r.Leaders) == 1 || (final && finalTie == "eliminate_tied") {
		r.Deaths = append([]int(nil), r.Leaders...)
	}
	return r
}

func (s State) mafiaTarget() int {
	choices := s.NightActions["mafia"]
	mafia := []int{}
	for _, seat := range s.NightAlive {
		if faction(s.Players[seat-1].Role) == "mafia" {
			mafia = append(mafia, seat)
		}
	}
	if len(mafia) == 0 {
		return 0
	}
	if s.Config.Mafia.Decision == "unanimous" {
		target := 0
		for _, seat := range mafia {
			d := choices[seat]
			if d.Reason != "confirmed" || d.Target == 0 {
				return 0
			}
			if target != 0 && target != d.Target {
				return 0
			}
			target = d.Target
		}
		return target
	}
	counts := map[int]int{}
	max := 0
	for _, seat := range mafia {
		d := choices[seat]
		if d.Reason == "confirmed" && d.Target > 0 {
			counts[d.Target]++
			if counts[d.Target] > max {
				max = counts[d.Target]
			}
		}
	}
	if max == 0 {
		return 0
	}
	leaders := []int{}
	for target, n := range counts {
		if n == max {
			leaders = append(leaders, target)
		}
	}
	if len(leaders) == 1 {
		return leaders[0]
	}
	if s.Config.Mafia.DonBreaksTie {
		don := s.roleSeat("don", false)
		if don != 0 {
			d := choices[don]
			for _, leader := range leaders {
				if d.Reason == "confirmed" && d.Target == leader {
					return leader
				}
			}
		}
	}
	return 0
}

func (s State) nightDecision(role string) Decision {
	actor := s.roleSeat(role, false)
	if actor == 0 {
		return Decision{}
	}
	return s.NightActions[role][actor]
}

func (s State) checkResult(role string) string {
	d := s.nightDecision(role)
	if d.Reason != "confirmed" || d.Target == 0 {
		return "not_performed"
	}
	p := s.Players[d.Target-1]
	if role == "don" {
		if p.Role == "detective" {
			return "detective"
		}
		return "not_detective"
	}
	f := faction(p.Role)
	if p.Role == "don" && s.Config.Don.HiddenFromDetective {
		f = "city"
	}
	if s.Config.Detective.ResultMode == "mafia_only" {
		if f == "mafia" {
			return "mafia"
		}
		return "not_mafia"
	}
	return f
}

func (s *State) applyDeaths(seats []int, source string) {
	sort.Ints(seats)
	for _, seat := range seats {
		if seat < 1 || seat > len(s.Players) || !s.Players[seat-1].Alive {
			continue
		}
		s.Players[seat-1].Alive = false
		s.BlockDeaths = append(s.BlockDeaths, seat)
		s.Deaths = append(s.Deaths, Death{Seat: seat, Day: s.Day, Night: s.Night, Source: source})
		if s.Players[seat-1].Role == "kamikaze" && !s.KamikazeUsed && (s.Config.Kamikaze.Trigger == "any_death" || source == "day_vote") {
			s.PendingKamikaze = seat
		}
	}
}

func (s *State) resolveNight() {
	if s.NightResolved {
		return
	}
	attacks := []struct {
		source string
		target int
	}{{"mafia", s.mafiaTarget()}, {"maniac", s.nightDecision("maniac").Target}}
	if s.nightDecision("maniac").Reason != "confirmed" {
		attacks[1].target = 0
	}
	doctor := s.nightDecision("doctor")
	if doctor.Reason == "confirmed" && doctor.Target != 0 {
		blocked := 0
		for i := range attacks {
			if attacks[i].target == doctor.Target && (s.Config.Doctor.Protection == "all_attacks" || blocked == 0) {
				attacks[i].target = 0
				blocked++
			}
		}
		if doctor.Target == s.roleSeat("doctor", false) {
			s.DoctorSelfHeals++
		}
		s.DoctorPrevious = doctor.Target
	} else {
		s.DoctorPrevious = 0
	}
	immortal := s.roleSeat("immortal", false)
	if immortal != 0 && s.Players[immortal-1].Alive && (s.ImmortalCharges == nil || *s.ImmortalCharges > 0) {
		protected := false
		for i := range attacks {
			if attacks[i].target == immortal && (s.Config.Immortal.Scope == "all_night_attacks" || attacks[i].source == "mafia") {
				attacks[i].target = 0
				protected = true
			}
		}
		if protected && s.ImmortalCharges != nil {
			*s.ImmortalCharges--
		}
	}
	deaths := map[int]bool{}
	for _, a := range attacks {
		if a.target != 0 {
			deaths[a.target] = true
		}
	}
	seats := []int{}
	for seat := range deaths {
		seats = append(seats, seat)
	}
	s.BlockSource = "night"
	s.BlockDeaths = nil
	s.applyDeaths(seats, "night")
	s.NightResolved = true
}

func (s State) outcome() string {
	if s.PendingKamikaze != 0 {
		return ""
	}
	m, t, k := 0, 0, 0
	for _, p := range s.Players {
		if !p.Alive {
			continue
		}
		switch faction(p.Role) {
		case "mafia":
			m++
		case "city":
			t++
		case "maniac":
			k++
		}
	}
	if m+t+k == 0 {
		return "draw_all_dead"
	}
	if k == 1 && s.Config.Maniac.WinMode == "last_two" && m+t+k <= 2 {
		return "maniac"
	}
	if k == 1 && m+t == 0 {
		return "maniac"
	}
	if k == 0 && m == 0 && t > 0 {
		return "city"
	}
	if k == 0 && m > 0 && s.Config.Mafia.WinMode == "parity_without_maniac" && m >= t {
		return "mafia"
	}
	if k == 0 && m > 0 && s.Config.Mafia.WinMode == "eliminate_others" && t == 0 {
		return "mafia"
	}
	return ""
}
