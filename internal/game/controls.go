package game

// Controls is a read-only description of legal player input. The engine remains
// authoritative; callers must not infer permissions from the visible role.
type Controls struct {
	Targets []int    `json:"targets"`
	Actions []string `json:"actions"`
}

func (s State) Controls(actor int) Controls {
	c := Controls{Targets: []int{}, Actions: []string{}}
	if s.Execution != "RUNNING" || actor < 1 || actor > len(s.Players) {
		return c
	}
	p := s.Players[actor-1]
	if s.Phase == "DEAL" {
		if actor == s.DealSeat && p.Name != "" && !p.CardConfirmed {
			if s.DealCardVisible {
				c.Actions = append(c.Actions, "confirm")
			} else {
				c.Actions = append(c.Actions, "reveal")
			}
		}
		return c
	}
	if s.Phase == "READY" {
		if !p.Ready {
			c.Actions = append(c.Actions, "ready")
		}
		return c
	}
	w := s.Current()
	if w == nil || w.Status != "active" || !contains(w.Actors, actor) {
		return c
	}
	if _, done := w.Decisions[actor]; done {
		return c
	}
	switch w.Kind {
	case "speech", "defense", "farewell":
		if s.Config.Day.SpeakerMayFinishEarly {
			c.Actions = append(c.Actions, "finish")
		}
	case "nomination", "vote", "night_action", "kamikaze":
		c.Targets = append(c.Targets, s.choices(w, actor)...)
		if len(c.Targets) == 0 {
			return c
		}
		c.Actions = append(c.Actions, "select")
		if target, selected := w.Drafts[actor]; selected {
			c.Actions = append(c.Actions, "clear")
			if target != 0 {
				c.Actions = append(c.Actions, "confirm")
			}
		}
		if s.passAllowed(w) {
			c.Actions = append(c.Actions, "pass")
		}
	}
	return c
}
