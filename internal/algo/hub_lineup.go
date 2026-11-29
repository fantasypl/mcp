package algo

import (
	"fmt"
	"strings"

	"github.com/fantasypl/mcp/internal/fpl"
)

// The hub used to suggest only a bench order, so a starter who should have
// been benched (or a benched player who should start) went unflagged, though
// pick_xi caught it (tool bug 14). The hub now carries pick_xi's own
// suggestion for the next gameweek, built by the same code (suggestLineup).

// misselectionThreshold is the pick-score gain over the manager's current XI
// above which the hub warns of a misselection. Half a point keeps rounding
// noise and near-ties quiet.
const misselectionThreshold = 0.5

// HubSuggestedLineup is pick_xi's line-up for the manager's squad.
type HubSuggestedLineup struct {
	Formation   string  `json:"formation"`
	XIPickScore float64 `json:"xi_pick_score"`
	// CurrentXIPickScore is the manager's own starting XI on the same
	// scoring, and PickScoreGain the difference.
	CurrentXIPickScore  float64           `json:"current_xi_pick_score"`
	PickScoreGain       float64           `json:"pick_score_gain"`
	StartingXI          []HubLineupPlayer `json:"starting_xi"`
	Bench               []HubLineupPlayer `json:"bench"`
	ChangesFromYourXI   XIChanges         `json:"changes_from_your_xi"`
	MisselectionWarning string            `json:"misselection_warning,omitempty"`
	Basis               string            `json:"basis"`
}

// HubLineupPlayer is one player in the hub's suggested line-up.
type HubLineupPlayer struct {
	Slot            int     `json:"slot"`
	ElementID       int     `json:"element_id"`
	Name            string  `json:"name"`
	Position        string  `json:"position"`
	Opponent        string  `json:"opponent"`
	PickScore       float64 `json:"pick_score"`
	ProjectedPoints float64 `json:"projected_points"`
	InYourXI        bool    `json:"in_your_xi"`
}

const hubLineupBasis = "The same line-up pick_xi suggests for the next gameweek: each player's pick_score is projected_points plus a small set-piece bonus, and the best valid formation starts. pick_xi gives the full breakdown, alternative formations and captaincy."

// hubSuggestedLineup scores the squad as pick_xi does and compares the best
// line-up with the manager's current XI. It returns nil if the squad cannot
// fill a valid formation.
func (e *Engine) hubSuggestedLineup(picks []fpl.Pick, byID map[int]*fpl.Player, window map[int][]projectionFixture, fixtureMap map[int][]TeamFixture, gamesPlayed map[int]int, teams map[int]*fpl.Team) *HubSuggestedLineup {
	var squad []PickXIPlayer
	currentXI := make(map[int]bool, 11)
	for _, pk := range picks {
		p := byID[pk.Element]
		if p == nil {
			continue
		}
		if pk.Position <= 11 {
			currentXI[p.ID] = true
		}
		squad = append(squad, e.pickXIPlayer(p, window[p.Team], fixtureMap[p.Team], gamesPlayed[p.Team], teams, pk.Position <= 11))
	}
	current := 0.0
	for _, p := range squad {
		if currentXI[p.ID] {
			current += p.PickScore
		}
	}

	ranked, changes, ok := suggestLineup(squad, currentXI)
	if !ok {
		return nil
	}
	best := ranked[0]
	out := &HubSuggestedLineup{
		Formation: best.formation, XIPickScore: Round(best.score, 2),
		CurrentXIPickScore: Round(current, 2), PickScoreGain: Round(best.score-current, 2),
		ChangesFromYourXI: changes, Basis: hubLineupBasis,
	}
	brief := func(p PickXIPlayer) HubLineupPlayer {
		return HubLineupPlayer{
			Slot: p.Slot, ElementID: p.ID, Name: p.Name, Position: p.Position, Opponent: p.Opponent,
			PickScore: p.PickScore, ProjectedPoints: p.Components.ProjectedPoints, InYourXI: p.InYourXI,
		}
	}
	for _, p := range best.xi {
		out.StartingXI = append(out.StartingXI, brief(p))
	}
	for _, p := range best.bench {
		out.Bench = append(out.Bench, brief(p))
	}
	if out.PickScoreGain > misselectionThreshold && len(changes.In) > 0 {
		out.MisselectionWarning = fmt.Sprintf(
			"Your current XI scores %s below the suggested one (%s against %s). Start %s; bench %s. Run pick_xi for the full reasoning.",
			FloatStr(out.PickScoreGain), FloatStr(out.CurrentXIPickScore), FloatStr(out.XIPickScore),
			strings.Join(changes.In, ", "), strings.Join(changes.Out, ", "))
	}
	return out
}
