package algo

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Chip strategy answers "when should I use my remaining chips?" — and,
// critically, evaluates them as a *sequence* rather than independently. The
// single most valuable pattern in FPL chip strategy is Wildcard one gameweek
// before a mega Double Gameweek Bench Boost: the wildcard rebuilds the whole
// squad specifically so the bench boost has 15 players worth boosting, not
// just 11. Scoring each chip in isolation would miss that combo entirely, so
// Wildcard's score is computed *after*, and *aware of*, the best Bench Boost
// and Free Hit gameweeks.
//
// This also folds in dgw_intel's community-sourced DGW/BGW predictions,
// which routinely know about a rescheduled fixture before the FPL API
// reflects it — the gap between "a match got postponed" and "the makeup date
// is confirmed" can be weeks, and a manager holding a chip for that window
// needs the earlier signal.

// scanWindow is how many gameweeks ahead this scans for chip opportunities.
const chipScanWindow = 10

// allChips is every chip code the FPL API uses.
var allChips = []string{"wildcard", "bboost", "freehit", "3xc"}

var chipDisplay = map[string]string{
	"bboost":   "Bench Boost",
	"3xc":      "Triple Captain",
	"freehit":  "Free Hit",
	"wildcard": "Wildcard",
}

func displayName(code string) string {
	if d, ok := chipDisplay[code]; ok {
		return d
	}
	return code
}

// countDGWTeams counts teams with 2+ fixtures in gameweek gw — a confirmed
// double gameweek.
func countDGWTeams(fixtures []fpl.Fixture, gw int) int {
	counts := teamFixtureCounts(fixtures, gw)
	n := 0
	for _, c := range counts {
		if c >= 2 {
			n++
		}
	}
	return n
}

func teamFixtureCounts(fixtures []fpl.Fixture, gw int) map[int]int {
	counts := make(map[int]int)
	for i := range fixtures {
		f := &fixtures[i]
		if !f.InGameweek(gw) {
			continue
		}
		counts[f.TeamH]++
		counts[f.TeamA]++
	}
	return counts
}

// pendingFixture is one of a team's unscheduled (postponed) fixtures.
type pendingFixture struct {
	Opponent  int
	IsHome    bool
	FixtureID int
}

// predictDGWTeams finds teams with postponed fixtures (event=null, not yet
// finished) — the leading indicator that a future gameweek will become a
// DGW once the makeup date is confirmed. teamOrder preserves the order teams
// were first encountered scanning fixtures, matching the insertion order a
// The response map is built this way — several downstream displays
// iterate this order rather than sorting by team ID.
func predictDGWTeams(fixtures []fpl.Fixture) (pending map[int][]pendingFixture, teamOrder []int) {
	pending = make(map[int][]pendingFixture)
	seen := make(map[int]bool)

	addTeam := func(tid int) {
		if !seen[tid] {
			seen[tid] = true
			teamOrder = append(teamOrder, tid)
		}
	}

	for i := range fixtures {
		f := &fixtures[i]
		if _, ok := f.EventOf(); ok || f.Finished {
			continue
		}
		pending[f.TeamH] = append(pending[f.TeamH], pendingFixture{Opponent: f.TeamA, IsHome: true, FixtureID: f.ID})
		addTeam(f.TeamH)
		pending[f.TeamA] = append(pending[f.TeamA], pendingFixture{Opponent: f.TeamH, IsHome: false, FixtureID: f.ID})
		addTeam(f.TeamA)
	}
	return pending, teamOrder
}

// estimateLikelyDGWGameweeks guesses which upcoming gameweeks are likely to
// absorb a team's postponed fixture: a team with a pending game that
// currently has only 1 fixture in a scanned gameweek is a candidate — 2
// would already be a confirmed DGW, 0 means the postponement can't land
// there without becoming a 2-fixture week either.
func estimateLikelyDGWGameweeks(fixtures []fpl.Fixture, scanGWs []int, teamsWithPending map[int][]pendingFixture, teamOrder []int) map[int][]int {
	if len(teamsWithPending) == 0 {
		return nil
	}

	out := make(map[int][]int)
	for _, gw := range scanGWs {
		counts := teamFixtureCounts(fixtures, gw)
		var likely []int
		for _, tid := range teamOrder {
			if counts[tid] == 1 {
				likely = append(likely, tid)
			}
		}
		if len(likely) > 0 {
			out[gw] = likely
		}
	}
	return out
}

func countBlankingTeams(fixtures []fpl.Fixture, gw int, allTeamIDs map[int]bool) int {
	playing := make(map[int]bool)
	for i := range fixtures {
		f := &fixtures[i]
		if !f.InGameweek(gw) {
			continue
		}
		playing[f.TeamH] = true
		playing[f.TeamA] = true
	}
	n := 0
	for tid := range allTeamIDs {
		if !playing[tid] {
			n++
		}
	}
	return n
}

func avgFDRForGW(fixtures []fpl.Fixture, gw int) float64 {
	sum, n := 0.0, 0
	for i := range fixtures {
		f := &fixtures[i]
		if !f.InGameweek(gw) {
			continue
		}
		sum += float64(f.TeamHDifficulty) + float64(f.TeamADifficulty)
		n += 2
	}
	if n == 0 {
		return 3.0
	}
	return Round(sum/float64(n), 2)
}

func gwFixtureCount(fixtures []fpl.Fixture, gw int) int {
	n := 0
	for i := range fixtures {
		if fixtures[i].InGameweek(gw) {
			n++
		}
	}
	return n
}

// gwChipStats is the per-gameweek context every chip's scoring function reads.
type gwChipStats struct {
	dgwTeams          int
	predictedDGWTeams []int // team IDs, in scan order
	blankTeams        int
	avgFDR            float64
	fixtureCount      int
	fixtureMap        map[int][]TeamFixture
	// projected is every player's next-gameweek projection for this
	// gameweek (projectNextGameweek: 0 for a blank, doubled for a double).
	projected map[int]float64
}

func inIntSlice(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// scoreBBForGW scores a gameweek for Bench Boost. With a Wildcard still
// available, the bench will be rebuilt specifically for this gameweek, so
// the score is based on the gameweek's raw potential (DGW teams, fixture
// count) rather than the *current* bench, which is about to be replaced.
//
// Without a Wildcard the bench is the bench, so the score is what Bench
// Boost actually adds: the four bench players' projected points that week
// (projectNextGameweek, so a blank scores 0 and a double counts twice). A
// bench player whose club has a postponed fixture that may land in this
// gameweek earns half a second game, as an expected value.
func scoreBBForGW(stats *gwChipStats, benchPlayers []*fpl.Player, hasWildcard bool) float64 {
	if hasWildcard {
		score := 0.0
		score += float64(stats.dgwTeams) * 8.0
		score += float64(len(stats.predictedDGWTeams)) * 4.0
		score += float64(stats.fixtureCount) * 1.5
		score += (5 - stats.avgFDR) * 2.0
		return score
	}

	score := 0.0
	for _, p := range benchPlayers {
		pts := stats.projected[p.ID]
		score += pts
		if inIntSlice(stats.predictedDGWTeams, p.Team) && len(stats.fixtureMap[p.Team]) < 2 {
			score += pts * 0.5
		}
	}
	return score
}

// scoreFHForGW scores a gameweek for Free Hit: the projected points a
// one-week squad would add over the manager's own best XI that week.
//
// The one-week squad is the best-projected players for that gameweek, at
// most three per club, in a valid formation (chooseLineup). It ignores the
// budget, so it is an upper bound on the gain; the bias is the same every
// week, so it still ranks gameweeks fairly, which is all chip_score is for.
// A week where several of the manager's starters blank, or where doubles
// are concentrated in clubs the squad doesn't own, stands out.
func scoreFHForGW(stats *gwChipStats, squad []*fpl.Player, allPlayers []fpl.Player) float64 {
	own := make([]OptimalSquadSlot, 0, len(squad))
	for _, p := range squad {
		own = append(own, OptimalSquadSlot{ID: p.ID, Position: PositionMap[p.ElementType], ProjectedPoints: stats.projected[p.ID]})
	}
	gain := bestXIPoints(templateSquadForGW(stats, allPlayers)) - bestXIPoints(own)
	return max(0, gain)
}

// bestXIPoints is the projected points of the best XI chooseLineup finds in a
// squad.
func bestXIPoints(squad []OptimalSquadSlot) float64 {
	l := chooseLineup(squad)
	byID := make(map[int]float64, len(squad))
	for _, s := range squad {
		byID[s.ID] = s.ProjectedPoints
	}
	total := 0.0
	for _, id := range l.XI {
		total += byID[id]
	}
	return total
}

// templateSquadForGW picks, for one gameweek, the best-projected 2
// goalkeepers, 5 defenders, 5 midfielders and 3 forwards, at most three
// per club, greedily by projection. Budget is ignored (see scoreFHForGW).
func templateSquadForGW(stats *gwChipStats, allPlayers []fpl.Player) []OptimalSquadSlot {
	idx := make([]int, len(allPlayers))
	for i := range idx {
		idx[i] = i
	}
	sort.SliceStable(idx, func(a, b int) bool {
		pa, pb := stats.projected[allPlayers[idx[a]].ID], stats.projected[allPlayers[idx[b]].ID]
		if pa != pb {
			return pa > pb
		}
		return allPlayers[idx[a]].ID < allPlayers[idx[b]].ID
	})
	need := map[string]int{"GKP": 2, "DEF": 5, "MID": 5, "FWD": 3}
	perClub := map[int]int{}
	out := make([]OptimalSquadSlot, 0, 15)
	for _, i := range idx {
		p := &allPlayers[i]
		pos := PositionMap[p.ElementType]
		if need[pos] == 0 || perClub[p.Team] == maxPlayersPerClub {
			continue
		}
		need[pos]--
		perClub[p.Team]++
		out = append(out, OptimalSquadSlot{ID: p.ID, Position: pos, ProjectedPoints: stats.projected[p.ID]})
		if len(out) == 15 {
			break
		}
	}
	return out
}

// scoreTCForGW scores a gameweek for Triple Captain: the ceiling is whoever
// the best captain option in the manager's own squad is, doubled again if
// they have a double gameweek — a DGW captain effectively triples rather
// than doubles their output.
//
// Only squad players are ranked: Triple Captain is played on someone the
// manager owns, so a better captain elsewhere in the game is not an option
// (tool bug 7, where it suggested an unowned player).
func scoreTCForGW(e *Engine, stats *gwChipStats, squad []*fpl.Player) (float64, *fpl.Player, float64) {
	topScore := -999.0
	var topPlayer *fpl.Player
	topCaptainScore := 0.0

	for _, p := range squad {
		fixes := stats.fixtureMap[p.Team]
		captainScore := e.scorePlayer(p, fixes)
		chipScore := captainScore

		switch {
		case len(fixes) >= 2:
			chipScore *= 2.0
		case inIntSlice(stats.predictedDGWTeams, p.Team):
			chipScore *= 1.6
		}

		if chipScore > topScore {
			topScore = chipScore
			topPlayer = p
			topCaptainScore = captainScore
		}
	}
	if topPlayer == nil {
		return 0, nil, 0
	}

	dgwMult := 1.0
	if stats.dgwTeams > 0 {
		dgwMult += float64(stats.dgwTeams) * 0.15
	}
	if len(stats.predictedDGWTeams) > 0 {
		dgwMult += float64(len(stats.predictedDGWTeams)) * 0.1
	}
	return topScore * dgwMult, topPlayer, topCaptainScore
}

// scoreWCForGW scores a gameweek for Wildcard. Its value is overwhelmingly
// strategic: enabling the WC->BB combo dominates every other consideration,
// which is why this needs to already know the best Bench Boost and Free Hit
// gameweeks before it can score anything.
func scoreWCForGW(stats *gwChipStats, squadPlayers []*fpl.Player, bestBBGW, bestFHGW *int, chipsRemaining map[string]bool, gw int, gwStatsByGW map[int]*gwChipStats) float64 {
	score := 0.0

	if chipsRemaining["bboost"] && bestBBGW != nil {
		switch gw {
		case *bestBBGW - 1:
			bbStats := gwStatsByGW[*bestBBGW]
			dgwTeams := 0
			if bbStats != nil {
				dgwTeams = bbStats.dgwTeams + len(bbStats.predictedDGWTeams)
			}
			score += 50.0 + float64(dgwTeams)*5.0
		case *bestBBGW - 2:
			score += 25.0
		}
	}

	if chipsRemaining["freehit"] && bestFHGW != nil {
		notBBCombo := bestBBGW == nil || gw != *bestBBGW-1
		if gw == *bestFHGW-1 && notBBCombo {
			score += 15.0
		}
	}

	injuredCount := 0
	for _, p := range squadPlayers {
		if InjuryStatuses[p.Status] {
			injuredCount++
		}
	}
	score += float64(injuredCount) * 3.0

	badFormCount := 0
	for _, p := range squadPlayers {
		form := p.Form.Float()
		avgFDR := 3.0
		if fixes := stats.fixtureMap[p.Team]; len(fixes) > 0 {
			sum := 0.0
			for _, f := range fixes {
				sum += f.FDR
			}
			avgFDR = sum / float64(len(fixes))
		}
		if form <= 3.0 && avgFDR >= 3.5 {
			badFormCount++
		}
	}
	if badFormCount >= 4 {
		score += float64(badFormCount) * 3.0
	}

	squadTeamIDs := make(map[int]bool, len(squadPlayers))
	for _, p := range squadPlayers {
		squadTeamIDs[p.Team] = true
	}
	var nonSquadFDRs []float64
	for tid, fixes := range stats.fixtureMap {
		if squadTeamIDs[tid] {
			continue
		}
		for _, f := range fixes {
			nonSquadFDRs = append(nonSquadFDRs, f.FDR)
		}
	}
	if len(nonSquadFDRs) > 0 {
		sum := 0.0
		for _, f := range nonSquadFDRs {
			sum += f
		}
		score += (5 - sum/float64(len(nonSquadFDRs))) * 2.0
	}

	return score
}

// chipAssignment is one chip's outcome from the optimizer: which gameweek,
// its score, and — for Triple Captain only — the player it would be used on.
type chipAssignment struct {
	gw       int
	score    float64
	tcPlayer *fpl.Player
	// tcCaptainScore is tcPlayer's captain_score for the gameweek, before
	// any double-gameweek multiplier.
	tcCaptainScore float64
}

// findOptimalChipAssignment searches for the gameweek-to-chip assignment
// that maximises total value, under one hard constraint: no two chips share
// a gameweek. With up to 4 chips and a handful of strong per-chip candidate
// gameweeks each, brute-forcing every valid combination is cheap and exact —
// no need for anything cleverer.
//
// chips is iterated in a fixed canonical order (allChips' declaration order)
// rather than whatever order a Go map would give. This fixed order makes
// tie-breaking deterministic across runs. In practice this only matters when two full assignments tie
// exactly on total score, which needs several independent float sums to
// collide bit-for-bit — essentially never happens with real fixture data.
//
// It also returns each chip's score for every scanned gameweek, so the
// recommendations can show the alternatives (#54).
func findOptimalChipAssignment(chipsRemaining map[string]bool, scanGWs []int, gwStats map[int]*gwChipStats, benchPlayers, squadPlayers []*fpl.Player, allPlayers []fpl.Player, e *Engine) (map[string]chipAssignment, map[string]map[int]chipAssignment) {
	hasWildcard := chipsRemaining["wildcard"]
	wholeSquad := append(append([]*fpl.Player{}, squadPlayers...), benchPlayers...)

	bbScores := map[int]float64{}
	fhScores := map[int]float64{}
	tcResults := map[int]chipAssignment{}

	for _, gw := range scanGWs {
		stats := gwStats[gw]
		if chipsRemaining["bboost"] {
			bbScores[gw] = scoreBBForGW(stats, benchPlayers, hasWildcard)
		}
		if chipsRemaining["freehit"] {
			fhScores[gw] = scoreFHForGW(stats, wholeSquad, allPlayers)
		}
		if chipsRemaining["3xc"] {
			score, player, cs := scoreTCForGW(e, stats, wholeSquad)
			tcResults[gw] = chipAssignment{gw: gw, score: score, tcPlayer: player, tcCaptainScore: cs}
		}
	}

	bestBBGW := bestGWByScore(bbScores, scanGWs)
	bestFHGW := bestGWByScore(fhScores, scanGWs)

	wcScores := map[int]float64{}
	if chipsRemaining["wildcard"] {
		for _, gw := range scanGWs {
			wcScores[gw] = scoreWCForGW(gwStats[gw], squadPlayers, bestBBGW, bestFHGW, chipsRemaining, gw, gwStats)
		}
	}

	var chips []string
	for _, c := range allChips {
		if chipsRemaining[c] {
			chips = append(chips, c)
		}
	}

	tables := make(map[string]map[int]chipAssignment, len(chips))
	for _, chip := range chips {
		table := make(map[int]chipAssignment, len(scanGWs))
		for _, gw := range scanGWs {
			switch chip {
			case "bboost":
				table[gw] = chipAssignment{gw: gw, score: bbScores[gw]}
			case "freehit":
				table[gw] = chipAssignment{gw: gw, score: fhScores[gw]}
			case "wildcard":
				table[gw] = chipAssignment{gw: gw, score: wcScores[gw]}
			case "3xc":
				table[gw] = tcResults[gw]
			}
		}
		tables[chip] = table
	}

	scoresFor := func(chip string) map[int]float64 {
		switch chip {
		case "bboost":
			return bbScores
		case "freehit":
			return fhScores
		case "wildcard":
			return wcScores
		case "3xc":
			out := make(map[int]float64, len(tcResults))
			for gw, r := range tcResults {
				out[gw] = r.score
			}
			return out
		}
		return nil
	}

	if len(chips) <= 1 {
		result := make(map[string]chipAssignment)
		for _, chip := range chips {
			if chip == "3xc" {
				if bestGW := bestGWByScore(scoresFor(chip), scanGWs); bestGW != nil {
					result[chip] = tcResults[*bestGW]
				}
				continue
			}
			scores := scoresFor(chip)
			if bestGW := bestGWByScore(scores, scanGWs); bestGW != nil {
				result[chip] = chipAssignment{gw: *bestGW, score: scores[*bestGW]}
			}
		}
		return result, tables
	}

	// Multiple chips: brute-force every assignment of chips to distinct
	// gameweeks in the scan window, at most 10*9*8*7 = 5,040.
	//
	// The chips' scores are in different units (Bench Boost and Free Hit
	// in projected points, Triple Captain in captain_score, Wildcard in
	// its own strategic points), so summing them raw would let whichever
	// chip has the biggest numbers decide every other chip's week. Each
	// score is therefore taken as a share of that chip's own best week
	// (1.0 at its best, 0 at or below zero), and the search maximises the
	// sum of shares: the schedule that loses least against each chip's
	// ideal week.
	candidates := make(map[string][]int, len(chips))
	bestByChip := make(map[string]float64, len(chips))
	for _, chip := range chips {
		scores := scoresFor(chip)
		gws := make([]int, 0, len(scores))
		for _, gw := range scanGWs {
			if v, ok := scores[gw]; ok {
				gws = append(gws, gw)
				bestByChip[chip] = max(bestByChip[chip], v)
			}
		}
		candidates[chip] = gws
	}
	share := func(chip string, score float64) float64 {
		if bestByChip[chip] <= 0 || score <= 0 {
			return 0
		}
		return score / bestByChip[chip]
	}

	// Wildcard's score depends on where Bench Boost and Free Hit land (the
	// Wildcard-then-Bench-Boost combo), so it is searched last and scored
	// against the weeks this assignment actually gives them, not their
	// independent best weeks.
	slices.SortStableFunc(chips, func(a, b string) int {
		switch {
		case a == "wildcard" && b != "wildcard":
			return 1
		case b == "wildcard" && a != "wildcard":
			return -1
		}
		return 0
	})
	current := make(map[string]chipAssignment, len(chips))
	usedGWs := make(map[int]bool, len(chips))
	wcScoreGiven := func(gw int) float64 {
		var bb, fh *int
		if a, ok := current["bboost"]; ok {
			bb = ptr(a.gw)
		}
		if a, ok := current["freehit"]; ok {
			fh = ptr(a.gw)
		}
		return scoreWCForGW(gwStats[gw], squadPlayers, bb, fh, chipsRemaining, gw, gwStats)
	}

	best := make(map[string]chipAssignment)
	bestTotal := -999.0

	var search func(idx int, runningTotal float64)
	search = func(idx int, runningTotal float64) {
		if idx == len(chips) {
			if runningTotal > bestTotal {
				bestTotal = runningTotal
				best = make(map[string]chipAssignment, len(current))
				for k, v := range current {
					best[k] = v
				}
			}
			return
		}
		chip := chips[idx]
		scores := scoresFor(chip)
		for _, gw := range candidates[chip] {
			if usedGWs[gw] {
				continue
			}
			var a chipAssignment
			switch chip {
			case "3xc":
				a = tcResults[gw]
			case "wildcard":
				a = chipAssignment{gw: gw, score: wcScoreGiven(gw)}
			default:
				a = chipAssignment{gw: gw, score: scores[gw]}
			}
			current[chip] = a
			usedGWs[gw] = true
			search(idx+1, runningTotal+share(chip, a.score))
			delete(usedGWs, gw)
			delete(current, chip)
		}
	}
	search(0, 0.0)

	// Rescore Wildcard's table against the weeks the schedule gives Bench
	// Boost and Free Hit, so its confidence and runner-up compare the same
	// combo the recommendation describes.
	if _, ok := best["wildcard"]; ok {
		for k, v := range best {
			current[k] = v
		}
		delete(current, "wildcard")
		table := make(map[int]chipAssignment, len(scanGWs))
		for _, gw := range scanGWs {
			table[gw] = chipAssignment{gw: gw, score: wcScoreGiven(gw)}
		}
		tables["wildcard"] = table
	}

	return best, tables
}

// ---------------------------------------------------------------------------
// Output shapes. Each chip type's recommendation has a genuinely different
// field set for each chip (Triple Captain has a suggested_captain, Wildcard
// has squad_issues, Free Hit's gw_details carries an extra blank_teams
// field none of the others do) — modelled here as four distinct structs
// rather than one struct with optional fields, for the same reason
// TransferSuggestions returns `any`: a shared struct with omitempty would
// have nowhere honest to put "this field is a real 0" versus "this field
// was never part of this shape."
// ---------------------------------------------------------------------------

type ChipUsageDisplay struct {
	Chip     string `json:"chip"`
	Gameweek int    `json:"gameweek"`
}

// NoChipsRemainingResult is returned once every chip has been used —
// entirely different keys from the normal result (no scan_window,
// pending_dgws etc.; has a message the normal result never has).
type NoChipsRemainingResult struct {
	TeamID          int                `json:"team_id"`
	Gameweek        int                `json:"gameweek"`
	ChipsRemaining  []string           `json:"chips_remaining"`
	ChipsUsed       []ChipUsageDisplay `json:"chips_used"`
	Recommendations []any              `json:"recommendations"`
	Message         string             `json:"message"`
}

type ChipStrategyResult struct {
	Error string `json:"error,omitempty"`

	TeamID   int `json:"team_id"`
	Gameweek int `json:"gameweek"`
	// CurrentGameweek is FPL's current gameweek (the latest to have
	// started); PlanningGameweek is the one this advice is for, the next
	// deadline. The older Gameweek field is kept for compatibility: here it is the current gameweek.

	CurrentGameweek  int                  `json:"current_gameweek"`
	PlanningGameweek int                  `json:"planning_gameweek"`
	ScanWindow       string               `json:"scan_window"`
	ChipsRemaining   []string             `json:"chips_remaining"`
	ChipsUsed        []ChipUsageDisplay   `json:"chips_used"`
	Recommendations  []any                `json:"recommendations"`
	PendingDGWs      *PendingDGWsSummary  `json:"pending_dgws,omitempty"`
	CommunityIntel   *ChipsCommunityIntel `json:"community_intel,omitempty"`
	// ChipPlaysByGW is keyed by gameweek number as a string, since JSON
	// object keys are always strings — the internal map has int keys and
	// json.dumps stringifies them the same way on encode.
	//
	// Deprecated: JSON sorts object keys as strings (1, 10, 2, ...). Use
	// ChipPlays, the same data in gameweek order.
	ChipPlaysByGW map[string]map[string]int `json:"chip_plays_by_gw,omitempty"`
	// ChipPlays is how many managers played each chip, per gameweek, in
	// gameweek order.
	ChipPlays []ChipPlaysGW `json:"chip_plays,omitempty"`

	// UseOrLose is set while the first half's chips are in play: how many
	// gameweeks are left before they expire after GW19.
	UseOrLose *ChipUseOrLose `json:"use_or_lose,omitempty"`
	// Schedule is the recommended gameweek for each remaining chip, one
	// chip per gameweek, in gameweek order. ScheduleBasis says how it was
	// chosen.
	Schedule      []ChipScheduleEntry `json:"schedule"`
	ScheduleBasis string              `json:"schedule_basis"`

	// ConfidenceScale documents chip_score and confidence (#54).
	ConfidenceScale string `json:"confidence_scale"`
	// SeasonOutlook lists confirmed doubles and blanks after the scan
	// window.
	SeasonOutlook []SeasonOutlookGW `json:"season_outlook"`
	// LeagueChips is set when a league_id is given: each rival's chips left
	// this half of the season.
	LeagueChips     []LeagueChipsRow `json:"league_chips,omitempty"`
	LeagueChipsNote string           `json:"league_chips_note,omitempty"`
}

// ChipPlaysGW is one gameweek's chip plays across all managers.
type ChipPlaysGW struct {
	Gameweek int            `json:"gameweek"`
	Plays    map[string]int `json:"plays"`
}

// ChipUseOrLose is the deadline for the first half's chips.
type ChipUseOrLose struct {
	DeadlineGameweek int      `json:"deadline_gameweek"`
	GameweeksLeft    int      `json:"gameweeks_left"`
	ChipsLeft        []string `json:"chips_left"`
	// Warning is set when the chips left nearly fill, or overfill, the
	// gameweeks left, since only one chip can be played per gameweek.
	Warning string `json:"warning,omitempty"`
}

// ChipScheduleEntry is one chip in the joint schedule.
type ChipScheduleEntry struct {
	Gameweek  int     `json:"gameweek"`
	Chip      string  `json:"chip"`
	ChipCode  string  `json:"chip_code"`
	ChipScore float64 `json:"chip_score"`
}

// chipScheduleBasis states how Schedule is chosen.
const chipScheduleBasis = "Joint schedule: every remaining chip gets its own gameweek in the scan window (one chip per gameweek, first-half chips by GW19). Because each chip's chip_score has its own units, the schedule maximises the sum of each chip's score as a share of that chip's own best gameweek, so no chip's larger numbers decide the others' weeks. Wildcard is scored against the weeks the schedule gives Bench Boost and Free Hit, so a Wildcard-then-Bench-Boost pairing is kept together."

// chipUseOrLose builds the first-half deadline warning, or returns nil
// once the second half has started.
func chipUseOrLose(nextGW int, chipsLeft []string) *ChipUseOrLose {
	const deadline = 19
	if nextGW > deadline || len(chipsLeft) == 0 {
		return nil
	}
	left := deadline - nextGW + 1
	u := &ChipUseOrLose{DeadlineGameweek: deadline, GameweeksLeft: left, ChipsLeft: chipsLeft}
	n := len(chipsLeft)
	switch {
	case n > left:
		u.Warning = fmt.Sprintf("%d chips left but only %d gameweeks before they expire after GW%d: with one chip per gameweek, %d will be lost.", n, left, deadline, n-left)
	case n == left:
		u.Warning = fmt.Sprintf("%d chips left and %d gameweeks before they expire after GW%d: every remaining gameweek needs a chip, or one is lost.", n, left, deadline)
	case n == left-1:
		u.Warning = fmt.Sprintf("%d chips left and %d gameweeks before they expire after GW%d: only one gameweek can go without a chip.", n, left, deadline)
	}
	return u
}

// chipSchedule lists the assignment in gameweek order.
func chipSchedule(assignment map[string]chipAssignment) []ChipScheduleEntry {
	out := make([]ChipScheduleEntry, 0, len(assignment))
	for code, a := range assignment {
		out = append(out, ChipScheduleEntry{Gameweek: a.gw, Chip: displayName(code), ChipCode: code, ChipScore: Round(a.score, 1)})
	}
	slices.SortFunc(out, func(a, b ChipScheduleEntry) int { return a.Gameweek - b.Gameweek })
	return out
}

type BBoostGWDetails struct {
	DGWTeams          int     `json:"dgw_teams"`
	PredictedDGWTeams int     `json:"predicted_dgw_teams"`
	FixtureCount      int     `json:"fixture_count"`
	AvgFDR            float64 `json:"avg_fdr"`
}

type BBoostRecommendation struct {
	Chip                string          `json:"chip"`
	ChipCode            string          `json:"chip_code"`
	RecommendedGameweek int             `json:"recommended_gameweek"`
	ConfidenceScore     float64         `json:"confidence_score"` // deprecated: the same number as chip_score
	Reasoning           string          `json:"reasoning"`
	GWDetails           BBoostGWDetails `json:"gw_details"`
	ChipConfidence
}

type SuggestedCaptain struct {
	ID   int     `json:"id"`
	Name string  `json:"name"`
	Team string  `json:"team"`
	Form float64 `json:"form"`
	// CaptainScore is captain_pick's score for this player in the
	// recommended gameweek, before any double-gameweek multiplier.
	CaptainScore float64 `json:"captain_score"`
}

type TCRecommendation struct {
	Chip                string            `json:"chip"`
	ChipCode            string            `json:"chip_code"`
	RecommendedGameweek int               `json:"recommended_gameweek"`
	ConfidenceScore     float64           `json:"confidence_score"` // deprecated: the same number as chip_score
	Reasoning           string            `json:"reasoning"`
	GWDetails           BBoostGWDetails   `json:"gw_details"`
	SuggestedCaptain    *SuggestedCaptain `json:"suggested_captain,omitempty"`
	ChipConfidence
}

type FreeHitGWDetails struct {
	DGWTeams          int     `json:"dgw_teams"`
	PredictedDGWTeams int     `json:"predicted_dgw_teams"`
	BlankTeams        int     `json:"blank_teams"`
	FixtureCount      int     `json:"fixture_count"`
	AvgFDR            float64 `json:"avg_fdr"`
}

type FreeHitRecommendation struct {
	Chip                string           `json:"chip"`
	ChipCode            string           `json:"chip_code"`
	RecommendedGameweek int              `json:"recommended_gameweek"`
	ConfidenceScore     float64          `json:"confidence_score"` // deprecated: the same number as chip_score
	Reasoning           string           `json:"reasoning"`
	GWDetails           FreeHitGWDetails `json:"gw_details"`
	ChipConfidence
}

type SquadIssues struct {
	PoorFormToughFixtures []string `json:"poor_form_tough_fixtures"`
	InjuredOrDoubtful     []string `json:"injured_or_doubtful"`
}

type WildcardRecommendation struct {
	Chip                string          `json:"chip"`
	ChipCode            string          `json:"chip_code"`
	RecommendedGameweek int             `json:"recommended_gameweek"`
	ConfidenceScore     float64         `json:"confidence_score"` // deprecated: the same number as chip_score
	Reasoning           string          `json:"reasoning"`
	SquadIssues         SquadIssues     `json:"squad_issues"`
	GWDetails           BBoostGWDetails `json:"gw_details"`
	ChipConfidence
}

type PendingDGWsSummary struct {
	Summary string           `json:"summary"`
	Teams   []PendingDGWTeam `json:"teams"`
}

type PendingDGWTeam struct {
	Team                string   `json:"team"`
	TeamID              int      `json:"team_id"`
	UnscheduledFixtures []string `json:"unscheduled_fixtures"`
	LikelyDGWGameweeks  []int    `json:"likely_dgw_gameweeks"`
}

// ChipsCommunityIntel mirrors the subset of CommunityIntel chip strategy
// surfaces, only when at least one field is non-empty (see the
// `if intel_summary:` guard) — omitempty here is safe, unlike elsewhere in
// implementation, because callers already treat "empty" and "absent" the same
// way.
type ChipsCommunityIntel struct {
	PredictedDGWs map[string]SourcedMention `json:"predicted_dgws,omitempty"`
	PredictedBGWs map[string]SourcedMention `json:"predicted_bgws,omitempty"`
	Sources       []string                  `json:"sources,omitempty"`
	SourceErrors  []string                  `json:"source_errors,omitempty"`
	// ValidationNotes says what was left out or downgraded when the
	// scraped intel was checked against this season's clubs and fixtures.
	ValidationNotes []string `json:"validation_notes,omitempty"`
}

func (c *ChipsCommunityIntel) empty() bool {
	return c == nil || (len(c.PredictedDGWs) == 0 && len(c.PredictedBGWs) == 0 && len(c.Sources) == 0 && len(c.SourceErrors) == 0 && len(c.ValidationNotes) == 0)
}

// ChipStrategy recommends which of the remaining chips to play, and when.
func (e *Engine) ChipStrategy(ctx context.Context, teamID int) (any, error) {
	bootstrap, err := e.client.Bootstrap(ctx)
	if err != nil {
		return nil, err
	}
	fixtures, err := e.client.Fixtures(ctx)
	if err != nil {
		return nil, err
	}
	currentGW := bootstrap.CurrentGameweek()
	nextGW := bootstrap.NextGameweek()

	picks, err := e.client.TeamPicks(ctx, teamID, currentGW)
	if err != nil {
		return &ChipStrategyResult{
			Error: fmt.Sprintf("Could not fetch picks for team %d. Check the team ID is correct.", teamID),
		}, nil
	}
	history, err := e.client.TeamHistory(ctx, teamID)
	if err != nil {
		return nil, err
	}

	// Chips reset at the season's halfway point (after GW19), so "used"
	// means used within the current half, exactly mirroring
	// league_analyzer's chipsRemaining (same rule, independently
	// implemented independently — not shared code here either).
	const halfwayGW = 19
	usedNames := make(map[string]bool)
	for _, c := range history.Chips {
		inSecondHalf := c.Event > halfwayGW
		if (currentGW > halfwayGW) == inSecondHalf {
			usedNames[c.Name] = true
		}
	}
	chipsRemaining := make(map[string]bool)
	for _, c := range allChips {
		if !usedNames[c] {
			chipsRemaining[c] = true
		}
	}

	chipsUsedDisplay := make([]ChipUsageDisplay, 0, len(history.Chips))
	for _, c := range history.Chips {
		chipsUsedDisplay = append(chipsUsedDisplay, ChipUsageDisplay{Chip: displayName(c.Name), Gameweek: c.Event})
	}

	if len(chipsRemaining) == 0 {
		return &NoChipsRemainingResult{
			TeamID: teamID, Gameweek: currentGW,
			ChipsRemaining: []string{}, ChipsUsed: chipsUsedDisplay,
			Recommendations: []any{}, Message: "All chips have been used this season.",
		}, nil
	}

	playersByID := make(map[int]*fpl.Player, len(bootstrap.Elements))
	for i := range bootstrap.Elements {
		playersByID[bootstrap.Elements[i].ID] = &bootstrap.Elements[i]
	}
	teams := teamsByID(bootstrap)
	allTeamIDs := make(map[int]bool, len(bootstrap.Teams))
	for i := range bootstrap.Teams {
		allTeamIDs[bootstrap.Teams[i].ID] = true
	}

	var squadPlayers, benchPlayers []*fpl.Player
	for _, pick := range picks.Picks {
		p := playersByID[pick.Element]
		if p == nil {
			continue
		}
		if pick.Position <= 11 {
			squadPlayers = append(squadPlayers, p)
		} else {
			benchPlayers = append(benchPlayers, p)
		}
	}

	// The scan stops at GW19 while the first half's chips are in play: they
	// expire after it, and GW20 brings a new set (#54).
	lastScanGW := 38
	if nextGW <= halfwayGW {
		lastScanGW = halfwayGW
	}
	scanGWs := make([]int, 0, chipScanWindow)
	for gw := nextGW; gw < nextGW+chipScanWindow && gw <= lastScanGW; gw++ {
		scanGWs = append(scanGWs, gw)
	}

	teamsWithPending, pendingOrder := predictDGWTeams(fixtures)
	likelyDGWGWs := estimateLikelyDGWGameweeks(fixtures, scanGWs, teamsWithPending, pendingOrder)

	// Community intel is best-effort: a source being down or slow must never
	// break chip strategy, only narrow it back to API-only predictions.
	//
	// The scraped intel is validated against this season's clubs and FPL's
	// own fixture list before anything uses it (see chips_intel.go).
	var communityIntel *CommunityIntel
	var intelNotes []string
	if ci, err := e.IntelFetcher.Fetch(ctx); err == nil && ci != nil {
		communityIntel, intelNotes = validateCommunityIntel(ci, teams, fixtures, nextGW)
		likelyDGWGWs = mergeLikelyDGWWithIntel(likelyDGWGWs, communityIntel, teams)
	}

	predictedBlankTeams := make(map[int][]int) // gw -> team IDs
	if communityIntel != nil {
		shortToID := make(map[string]int, len(teams))
		for id, t := range teams {
			if t != nil {
				shortToID[t.ShortName] = id
			}
		}
		for gwStr, mention := range communityIntel.BGWs {
			gw, err := strconv.Atoi(gwStr)
			if err != nil {
				continue
			}
			var ids []int
			for _, short := range mention.Teams {
				if id, ok := shortToID[short]; ok {
					ids = append(ids, id)
				}
			}
			if len(ids) > 0 {
				predictedBlankTeams[gw] = ids
			}
		}
	}

	gwStats := make(map[int]*gwChipStats, len(scanGWs))
	gamesPlayed := teamGamesPlayed(fixtures)
	for _, gw := range scanGWs {
		dgwTeams := countDGWTeams(fixtures, gw)
		blankTeams := countBlankingTeams(fixtures, gw, allTeamIDs)
		avgFDR := avgFDRForGW(fixtures, gw)
		fixCount := gwFixtureCount(fixtures, gw)
		fixtureMap := buildFixtureMap(fixtures, gw, teams)
		predictedDGW := likelyDGWGWs[gw]

		playing := make(map[int]bool)
		for i := range fixtures {
			if fixtures[i].InGameweek(gw) {
				playing[fixtures[i].TeamH] = true
				playing[fixtures[i].TeamA] = true
			}
		}
		extraBlanks := 0
		for _, tid := range predictedBlankTeams[gw] {
			if playing[tid] {
				extraBlanks++
			}
		}

		window := buildProjectionWindow(fixtures, gw, 1)
		projected := make(map[int]float64, len(bootstrap.Elements))
		for i := range bootstrap.Elements {
			p := &bootstrap.Elements[i]
			if inIntSlice(predictedBlankTeams[gw], p.Team) {
				projected[p.ID] = 0 // validated community intel says the club blanks
				continue
			}
			projected[p.ID] = projectNextGameweek(p, window[p.Team], gamesPlayed[p.Team])
		}

		gwStats[gw] = &gwChipStats{
			dgwTeams: dgwTeams, predictedDGWTeams: predictedDGW,
			blankTeams: blankTeams + extraBlanks, avgFDR: avgFDR,
			fixtureCount: fixCount, fixtureMap: fixtureMap, projected: projected,
		}
	}

	assignment, scoreTables := findOptimalChipAssignment(chipsRemaining, scanGWs, gwStats, benchPlayers, squadPlayers, bootstrap.Elements, e)

	recommendations := buildChipRecommendations(assignment, gwStats, teams, squadPlayers)
	addChipConfidence(recommendations, scoreTables, scanGWs, gwStats, benchPlayers)

	var pendingSummary *PendingDGWsSummary
	if len(teamsWithPending) > 0 {
		teamsOut := make([]PendingDGWTeam, 0, len(pendingOrder))
		for _, tid := range pendingOrder {
			var opponents []string
			for _, pf := range teamsWithPending[tid] {
				venue := "away"
				if pf.IsHome {
					venue = "home"
				}
				opponents = append(opponents, fmt.Sprintf("%s (%s)", shortName(teams[pf.Opponent]), venue))
			}
			var likelyGWs []int
			for _, gw := range scanGWs {
				if inIntSlice(likelyDGWGWs[gw], tid) {
					likelyGWs = append(likelyGWs, gw)
				}
			}
			if likelyGWs == nil {
				likelyGWs = []int{}
			}
			teamsOut = append(teamsOut, PendingDGWTeam{
				Team: shortName(teams[tid]), TeamID: tid,
				UnscheduledFixtures: opponents, LikelyDGWGameweeks: likelyGWs,
			})
		}
		pendingSummary = &PendingDGWsSummary{
			Summary: fmt.Sprintf(
				"%d teams have postponed fixtures that will create future DGWs. Consider waiting for official scheduling before using Triple Captain or Bench Boost.",
				len(teamsWithPending)),
			Teams: teamsOut,
		}
	}

	var intelSummary *ChipsCommunityIntel
	if communityIntel != nil {
		s := &ChipsCommunityIntel{
			Sources: communityIntel.SourcesChecked, SourceErrors: communityIntel.Errors,
			ValidationNotes: intelNotes,
		}
		if len(communityIntel.DGWs) > 0 {
			s.PredictedDGWs = communityIntel.DGWs
		}
		if len(communityIntel.BGWs) > 0 {
			s.PredictedBGWs = communityIntel.BGWs
		}
		if !s.empty() {
			intelSummary = s
		}
	}

	scanWindow := "N/A"
	if len(scanGWs) > 0 {
		scanWindow = fmt.Sprintf("GW%d-GW%d", scanGWs[0], scanGWs[len(scanGWs)-1])
	}

	chipsRemainingDisplay := make([]string, 0, len(chipsRemaining))
	for _, c := range allChips {
		if chipsRemaining[c] {
			chipsRemainingDisplay = append(chipsRemainingDisplay, displayName(c))
		}
	}

	lastScanned := nextGW - 1
	if len(scanGWs) > 0 {
		lastScanned = scanGWs[len(scanGWs)-1]
	}
	result := &ChipStrategyResult{
		TeamID: teamID, Gameweek: currentGW, CurrentGameweek: currentGW, PlanningGameweek: nextGW, ScanWindow: scanWindow,
		ChipsRemaining: chipsRemainingDisplay, ChipsUsed: chipsUsedDisplay,
		Recommendations: recommendations, PendingDGWs: pendingSummary, CommunityIntel: intelSummary,
		ConfidenceScale: chipConfidenceScale,
		UseOrLose:       chipUseOrLose(nextGW, chipsRemainingDisplay),
		Schedule:        chipSchedule(assignment),
		ScheduleBasis:   chipScheduleBasis,
		SeasonOutlook:   seasonOutlook(fixtures, lastScanned+1, allTeamIDs, communityIntel),
	}

	// Chip usage trends: both the scanned upcoming window and every finished
	// gameweek, so a caller can reason about community timing ("80k
	// managers used BB in GW34"). Two separate passes over events because
	// this is intentional — the second pass can revisit a gameweek
	// the first already touched (a finished GW inside the scan window,
	// possible right at a season's start/rollover), and the second write
	// simply overwrites the first with the same finished-event data.
	chipPlaysByGW := make(map[string]map[string]int)
	inScan := make(map[int]bool, len(scanGWs))
	for _, gw := range scanGWs {
		inScan[gw] = true
	}
	for i := range bootstrap.Events {
		ev := &bootstrap.Events[i]
		if ev.ID < nextGW || !inScan[ev.ID] {
			continue
		}
		if len(ev.ChipPlays) > 0 {
			chipPlaysByGW[strconv.Itoa(ev.ID)] = chipPlaysMap(ev.ChipPlays)
		}
	}
	for i := range bootstrap.Events {
		ev := &bootstrap.Events[i]
		if !ev.Finished {
			continue
		}
		if len(ev.ChipPlays) > 0 {
			chipPlaysByGW[strconv.Itoa(ev.ID)] = chipPlaysMap(ev.ChipPlays)
		}
	}
	if len(chipPlaysByGW) > 0 {
		result.ChipPlaysByGW = chipPlaysByGW
		for _, key := range sortedGWKeys(chipPlaysByGW) {
			gw, _ := strconv.Atoi(key)
			result.ChipPlays = append(result.ChipPlays, ChipPlaysGW{Gameweek: gw, Plays: chipPlaysByGW[key]})
		}
	}

	return result, nil
}

func chipPlaysMap(plays []fpl.ChipPlay) map[string]int {
	out := make(map[string]int, len(plays))
	for _, p := range plays {
		out[displayName(p.ChipName)] = p.NumPlayed
	}
	return out
}

// mergeLikelyDGWWithIntel folds community-predicted DGWs into the API-derived
// estimate, translating team short_names to IDs. A short_name that doesn't
// resolve to a known team is dropped rather than erroring.
func mergeLikelyDGWWithIntel(likely map[int][]int, intel *CommunityIntel, teams map[int]*fpl.Team) map[int][]int {
	if intel == nil {
		return likely
	}
	shortToID := make(map[string]int, len(teams))
	for id, t := range teams {
		if t != nil {
			shortToID[t.ShortName] = id
		}
	}

	out := make(map[int][]int, len(likely))
	for gw, ids := range likely {
		out[gw] = append([]int(nil), ids...)
	}
	for gwStr, mention := range intel.DGWs {
		gw, err := strconv.Atoi(gwStr)
		if err != nil {
			continue
		}
		existing := make(map[int]bool)
		for _, id := range out[gw] {
			existing[id] = true
		}
		for _, short := range mention.Teams {
			if id, ok := shortToID[short]; ok {
				existing[id] = true
			}
		}
		if len(existing) > 0 {
			ids := make([]int, 0, len(existing))
			for id := range existing {
				ids = append(ids, id)
			}
			sort.Ints(ids)
			out[gw] = ids
		}
	}
	return out
}

// buildChipRecommendations turns the optimizer's assignment into the four
// chip-specific recommendation shapes, then sorts by recommended gameweek —
// with Wildcard first as a tiebreaker, so a WC->BB combo reads in the order a
// manager would actually action it. Ties in (gameweek, chip) genuinely cannot
// occur: the optimizer's used-gameweek constraint guarantees every chip in
// the assignment lands on a distinct gameweek.
func buildChipRecommendations(assignment map[string]chipAssignment, gwStats map[int]*gwChipStats, teams map[int]*fpl.Team, squadPlayers []*fpl.Player) []any {
	recs := make([]any, 0, len(assignment))

	if a, ok := assignment["bboost"]; ok {
		recs = append(recs, buildBBoostRecommendation(a, gwStats[a.gw], assignment))
	}
	if a, ok := assignment["3xc"]; ok {
		recs = append(recs, buildTCRecommendation(a, gwStats[a.gw], teams))
	}
	if a, ok := assignment["freehit"]; ok {
		recs = append(recs, buildFreeHitRecommendation(a, gwStats[a.gw]))
	}
	if a, ok := assignment["wildcard"]; ok {
		recs = append(recs, buildWildcardRecommendation(a, gwStats[a.gw], squadPlayers, assignment, gwStats))
	}

	chipOrder := map[string]int{"wildcard": 0, "bboost": 1, "freehit": 2, "3xc": 3}
	codeOf := func(v any) (string, int) {
		switch r := v.(type) {
		case *BBoostRecommendation:
			return r.ChipCode, r.RecommendedGameweek
		case *TCRecommendation:
			return r.ChipCode, r.RecommendedGameweek
		case *FreeHitRecommendation:
			return r.ChipCode, r.RecommendedGameweek
		case *WildcardRecommendation:
			return r.ChipCode, r.RecommendedGameweek
		}
		return "", 0
	}
	sort.SliceStable(recs, func(i, j int) bool {
		ci, gwi := codeOf(recs[i])
		cj, gwj := codeOf(recs[j])
		if gwi != gwj {
			return gwi < gwj
		}
		return chipOrder[ci] < chipOrder[cj]
	})

	return recs
}

func buildBBoostRecommendation(a chipAssignment, stats *gwChipStats, assignment map[string]chipAssignment) *BBoostRecommendation {
	var parts []string
	if stats.dgwTeams > 0 {
		parts = append(parts, fmt.Sprintf("%d teams have confirmed DGW", stats.dgwTeams))
	}
	if len(stats.predictedDGWTeams) > 0 {
		parts = append(parts, fmt.Sprintf("%d teams have potential DGW (postponed fixtures pending rescheduling)", len(stats.predictedDGWTeams)))
	}
	if stats.fixtureCount > 10 {
		parts = append(parts, fmt.Sprintf("%d fixtures scheduled", stats.fixtureCount))
	}
	parts = append(parts, "avg FDR "+FloatStr(stats.avgFDR))
	if wc, ok := assignment["wildcard"]; ok && wc.gw == a.gw-1 {
		parts = append(parts, fmt.Sprintf("use Wildcard in GW%d to rebuild bench specifically for this DGW", wc.gw))
	}

	return &BBoostRecommendation{
		Chip: "Bench Boost", ChipCode: "bboost", RecommendedGameweek: a.gw,
		ConfidenceScore: Round(a.score, 1), Reasoning: strings.Join(parts, ". ") + ".",
		GWDetails: BBoostGWDetails{
			DGWTeams: stats.dgwTeams, PredictedDGWTeams: len(stats.predictedDGWTeams),
			FixtureCount: stats.fixtureCount, AvgFDR: stats.avgFDR,
		},
	}
}

func buildTCRecommendation(a chipAssignment, stats *gwChipStats, teams map[int]*fpl.Team) *TCRecommendation {
	var parts []string
	if a.tcPlayer != nil {
		team := shortName(teams[a.tcPlayer.Team])
		parts = append(parts, fmt.Sprintf("Best captain option in your squad is %s (%s), captain_score %s", a.tcPlayer.WebName, team, FloatStr(Round(a.tcCaptainScore, 2))))
		fixes := stats.fixtureMap[a.tcPlayer.Team]
		switch {
		case len(fixes) > 1:
			parts = append(parts, fmt.Sprintf("%s has %d confirmed fixtures (DGW)", a.tcPlayer.WebName, len(fixes)))
		case inIntSlice(stats.predictedDGWTeams, a.tcPlayer.Team):
			parts = append(parts, fmt.Sprintf("%s's team has a postponed fixture pending", a.tcPlayer.WebName))
		}
	}
	if stats.dgwTeams > 0 {
		parts = append(parts, fmt.Sprintf("%d teams have confirmed DGW", stats.dgwTeams))
	}
	if len(stats.predictedDGWTeams) > 0 {
		parts = append(parts, fmt.Sprintf("%d teams likely to have DGW", len(stats.predictedDGWTeams)))
	}

	rec := &TCRecommendation{
		Chip: "Triple Captain", ChipCode: "3xc", RecommendedGameweek: a.gw,
		ConfidenceScore: Round(a.score, 1), Reasoning: strings.Join(parts, ". ") + ".",
		GWDetails: BBoostGWDetails{
			DGWTeams: stats.dgwTeams, PredictedDGWTeams: len(stats.predictedDGWTeams),
			FixtureCount: stats.fixtureCount, AvgFDR: stats.avgFDR,
		},
	}
	if a.tcPlayer != nil {
		rec.SuggestedCaptain = &SuggestedCaptain{
			ID: a.tcPlayer.ID, Name: a.tcPlayer.WebName, Team: shortName(teams[a.tcPlayer.Team]),
			Form: a.tcPlayer.Form.Float(), CaptainScore: Round(a.tcCaptainScore, 2),
		}
	}
	return rec
}

func buildFreeHitRecommendation(a chipAssignment, stats *gwChipStats) *FreeHitRecommendation {
	var parts []string
	if stats.blankTeams > 0 {
		parts = append(parts, fmt.Sprintf("%d teams have no fixture (blank GW)", stats.blankTeams))
	}
	if stats.blankTeams >= 10 {
		parts = append(parts, "major BGW — Free Hit is essential to field 11 playing players")
	}
	if stats.dgwTeams > 0 {
		parts = append(parts, fmt.Sprintf("%d teams have confirmed DGW", stats.dgwTeams))
	}
	if len(stats.predictedDGWTeams) > 0 {
		parts = append(parts, fmt.Sprintf("%d teams likely to have DGW", len(stats.predictedDGWTeams)))
	}
	parts = append(parts, fmt.Sprintf("a one-week squad projects about %s more points than your best XI this gameweek (budget not applied, so an upper bound)", FloatStr(Round(a.score, 1))))

	return &FreeHitRecommendation{
		Chip: "Free Hit", ChipCode: "freehit", RecommendedGameweek: a.gw,
		ConfidenceScore: Round(a.score, 1), Reasoning: strings.Join(parts, ". ") + ".",
		GWDetails: FreeHitGWDetails{
			DGWTeams: stats.dgwTeams, PredictedDGWTeams: len(stats.predictedDGWTeams),
			BlankTeams: stats.blankTeams, FixtureCount: stats.fixtureCount, AvgFDR: stats.avgFDR,
		},
	}
}

func buildWildcardRecommendation(a chipAssignment, stats *gwChipStats, squadPlayers []*fpl.Player, assignment map[string]chipAssignment, gwStats map[int]*gwChipStats) *WildcardRecommendation {
	var troubled, injured []string
	for _, p := range squadPlayers {
		form := p.Form.Float()
		avgFDR := 3.0
		if fixes := stats.fixtureMap[p.Team]; len(fixes) > 0 {
			sum := 0.0
			for _, f := range fixes {
				sum += f.FDR
			}
			avgFDR = sum / float64(len(fixes))
		}
		if form <= 3.0 && avgFDR >= 3.5 {
			troubled = append(troubled, p.WebName)
		}
		if InjuryStatuses[p.Status] {
			injured = append(injured, p.WebName)
		}
	}

	var parts []string
	if bb, ok := assignment["bboost"]; ok && a.gw == bb.gw-1 {
		bbStats := gwStats[bb.gw]
		parts = append(parts, fmt.Sprintf(
			"Wildcard→Bench Boost combo: rebuild squad and bench for GW%d mega DGW (%d confirmed + %d predicted DGW teams)",
			bb.gw, bbStats.dgwTeams, len(bbStats.predictedDGWTeams)))
	}
	if len(troubled) > 0 {
		shown := troubled
		if len(shown) > 4 {
			shown = shown[:4]
		}
		parts = append(parts, fmt.Sprintf("%d squad players have poor form + tough fixtures (%s)", len(troubled), strings.Join(shown, ", ")))
	}
	if len(injured) > 0 {
		shown := injured
		if len(shown) > 3 {
			shown = shown[:3]
		}
		parts = append(parts, fmt.Sprintf("%d injured/doubtful (%s)", len(injured), strings.Join(shown, ", ")))
	}
	if len(parts) == 0 {
		parts = append(parts, "good fixture swings available for replacements")
	}

	if troubled == nil {
		troubled = []string{}
	}
	if injured == nil {
		injured = []string{}
	}

	return &WildcardRecommendation{
		Chip: "Wildcard", ChipCode: "wildcard", RecommendedGameweek: a.gw,
		ConfidenceScore: Round(a.score, 1), Reasoning: strings.Join(parts, ". ") + ".",
		SquadIssues: SquadIssues{PoorFormToughFixtures: troubled, InjuredOrDoubtful: injured},
		GWDetails: BBoostGWDetails{
			DGWTeams: stats.dgwTeams, PredictedDGWTeams: len(stats.predictedDGWTeams),
			FixtureCount: stats.fixtureCount, AvgFDR: stats.avgFDR,
		},
	}
}

// bestGWByScore returns the gameweek with the highest score, breaking ties by
// earliest gameweek — equal values retain the first encountered gameweek,
// insertion order, and scanGWs (ascending) is exactly that insertion order
// here since every score map is built by iterating scanGWs.
func bestGWByScore(scores map[int]float64, scanGWs []int) *int {
	if len(scores) == 0 {
		return nil
	}
	var best *int
	bestScore := 0.0
	for _, gw := range scanGWs {
		s, ok := scores[gw]
		if !ok {
			continue
		}
		if best == nil || s > bestScore {
			g := gw
			best = &g
			bestScore = s
		}
	}
	return best
}
