package algo

import (
	"fmt"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Money left in the bank earns nothing, but it is not wasted either: it
// funds a later upgrade. So idle cash is never penalised in the
// optimisers' objective (that would push them into worse squads just to
// spend it). Instead, when an option leaves at least idleCashThreshold
// unspent, the result says so and names the best single upgrade that
// money pays for, which next gameweek's free transfer could make.

// idleCashThresholdTenths is the unspent budget, in tenths of a million,
// worth pointing out: 2.0m is about the gap between price tiers.
const idleCashThresholdTenths = 20

// CashUpgrade is one transfer that spare cash pays for.
type CashUpgrade struct {
	Out OptimalSquadSlot `json:"out"`
	In  OptimalSquadSlot `json:"in"`
	// ProjectedGain is how much the swap raises the squad's
	// projected_points (best XI plus discounted bench) over the same
	// window.
	ProjectedGain float64 `json:"projected_gain"`
	// ExtraCostM is what the swap takes from the bank.
	ExtraCostM float64 `json:"extra_cost_m"`
}

// bestCashUpgrade finds the swap of one squad player for a same-position
// player outside the squad that gains the most projected points, costs at
// most leftTenths more, and keeps every club within three. ok is false when
// no swap gains anything.
//
// The gain is measured on the optimisers' own objective (fplSquadValue:
// the best XI in full plus the bench at benchWeight), not the two players'
// raw projections, so upgrading a bench goalkeeper who will never start is
// worth what it is actually worth.
//
// Squad prices are what selling the player raises (Candidate.PriceTenths,
// which priceAtSelling set to the selling price for owned players).
func bestCashUpgrade(squad, pool []Candidate, leftTenths int) (out, in Candidate, gain float64, ok bool) {
	if leftTenths <= 0 {
		return Candidate{}, Candidate{}, 0, false
	}
	inSquad := make(map[int]bool, len(squad))
	clubs := make(map[int]int)
	for _, s := range squad {
		inSquad[s.ID] = true
		clubs[s.Club]++
	}
	const minGain = 0.5 // below this the swap is noise, not a use of cash
	best := minGain
	base := fplSquadValue(squad)
	trial := make([]Candidate, len(squad))
	for i, s := range squad {
		for _, c := range pool {
			if inSquad[c.ID] || c.Position != s.Position {
				continue
			}
			if c.PriceTenths-s.PriceTenths > leftTenths {
				continue
			}
			if c.Club != s.Club && clubs[c.Club] >= maxPlayersPerClub {
				continue
			}
			if c.Value <= s.Value {
				continue // cannot raise the objective
			}
			copy(trial, squad)
			trial[i] = c
			if g := fplSquadValue(trial) - base; g > best {
				best, out, in, ok = g, s, c, true
			}
		}
	}
	return out, in, best, ok
}

// fplSquadValue is a squad's value as both optimisers score it: the best
// starting XI in a valid formation in full, plus the bench at benchWeight.
func fplSquadValue(squad []Candidate) float64 {
	var byPos [5][]float64
	for _, c := range squad {
		byPos[c.Position] = append(byPos[c.Position], c.Value)
	}
	return lineupValue(byPos, SquadConstraints{PositionQuota: fplQuota, Lineup: &fplLineup})
}

// cashUpgradeSlots dresses an upgrade up with names for output.
func cashUpgradeSlots(out, in Candidate, gain float64, byID map[int]*fpl.Player, teams map[int]*fpl.Team) *CashUpgrade {
	po, pi := byID[out.ID], byID[in.ID]
	if po == nil || pi == nil {
		return nil
	}
	return &CashUpgrade{
		Out:           slotOf(po, teams, out.PriceTenths, out.Value),
		In:            slotOf(pi, teams, in.PriceTenths, in.Value),
		ProjectedGain: Round(gain, 2),
		ExtraCostM:    float64(max(0, in.PriceTenths-out.PriceTenths)) / 10,
	}
}

// idleCashNote words the follow-up for an option that leaves leftTenths
// unspent.
func idleCashNote(leftTenths int, up *CashUpgrade) string {
	if leftTenths < idleCashThresholdTenths {
		return ""
	}
	left := FloatStr(float64(leftTenths) / 10)
	if up == nil {
		return fmt.Sprintf("%sm is left unspent. No single swap turns it into more projected points, so it is kept as flexibility for later transfers.", left)
	}
	return fmt.Sprintf("%sm is left unspent. A follow-up transfer could use it: %s (%s) out, %s (%s) in, for %sm more and +%s projected points over the window. With a free transfer next gameweek that costs no hit.",
		left, up.Out.Name, up.Out.Team, up.In.Name, up.In.Team, FloatStr(up.ExtraCostM), FloatStr(up.ProjectedGain))
}

// squadIdleCashNote explains unspent budget on optimal_squad. The search
// already maximised projected points within the budget, so any money left
// buys nothing more under this model; it is flexibility for later
// transfers. When the search hit its time limit (optimal false), a better
// squad that spends it may exist.
func squadIdleCashNote(leftTenths int, optimal bool) string {
	if leftTenths < idleCashThresholdTenths {
		return ""
	}
	left := FloatStr(float64(leftTenths) / 10)
	if !optimal {
		return fmt.Sprintf("%sm is left unspent. The search hit its time limit, so a squad that spends it for more projected points may exist.", left)
	}
	return fmt.Sprintf("%sm is left unspent: the search found no squad within the budget that projects more points, so under this model the money buys nothing now. Keep it as flexibility for later transfers, or force a premium in with include_player_ids to see what that costs in projected points.", left)
}
