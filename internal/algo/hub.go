package algo

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/fantasypl/mcp/internal/fpl"
)

// ManagerHubResult is the aggregate report fpl_manager_hub returns: manager
// status, squad overview and health, and the output of every other
// team-scoped algorithm run against the same gameweek, so a client gets one
// coherent picture instead of six separate calls that could observe
// different cache states.
type ManagerHubResult struct {
	TeamID   int `json:"team_id"`
	Gameweek int `json:"gameweek"`
	// CurrentGameweek is FPL's current gameweek (the latest to have
	// started); PlanningGameweek is the one this advice is for, the next
	// deadline. The older Gameweek field is kept for compatibility: here it is the current gameweek.

	CurrentGameweek     int                `json:"current_gameweek"`
	PlanningGameweek    int                `json:"planning_gameweek"`
	PreppingFor         string             `json:"prepping_for"`
	GameweekStatus      fpl.GameweekStatus `json:"gameweek_status"` // next deadline and gameweek states; same helper as fpl://status
	ManagerStatus       *fpl.ManagerStatus `json:"manager_status"`
	SquadValue          float64            `json:"squad_value"`                   // at market prices
	SquadSellingValue   float64            `json:"squad_selling_value,omitempty"` // what FPL would pay for the squad; set when the transfer history is available
	Bank                float64            `json:"bank"`
	TotalBudget         float64            `json:"total_budget"` // bank plus squad_selling_value when set, else bank plus squad_value
	BudgetNote          string             `json:"budget_note"`  // says which prices total_budget used
	SeasonSummary       HubSeasonSummary   `json:"season_summary"`
	SquadSize           int                `json:"squad_size"`
	SquadValid          bool               `json:"squad_valid"`
	NumStarters         int                `json:"num_starters"`
	NumBench            int                `json:"num_bench"`
	Squad               []HubSquadEntry    `json:"squad"`                 // the manager's own picks; slots 12-15 are their real bench order
	SuggestedBenchOrder []HubBenchEntry    `json:"suggested_bench_order"` // bench re-ordered by projected_points; never alters Squad
	FDRBasis            string             `json:"fdr_basis"`
	// SuggestedLineup is pick_xi's line-up for this squad, with a warning
	// when the manager's current XI is misselected.
	SuggestedLineup       *HubSuggestedLineup  `json:"suggested_lineup"`
	ProjectedPointsBasis  string               `json:"projected_points_basis"` // what projected_points measures; see projection_next.go
	SquadHealth           HubSquadHealth       `json:"squad_health"`
	CaptainRecommendation []CaptainPick        `json:"captain_recommendation"`
	CaptainSignalNote     string               `json:"captain_signal_note,omitempty"` // set only when captain_score and projected_points disagree
	CaptainChoice         *HubCaptainChoice    `json:"captain_choice"`                // one captain from the starters, combining both signals
	TransferSuggestions   []TransferSuggestion `json:"transfer_suggestions"`
	DifferentialTargets   []Differential       `json:"differential_targets"`
	FixtureOutlook        HubFixtureOutlook    `json:"fixture_outlook"`
	PriceDropRisks        []HubPriceRisk       `json:"price_drop_risks"`
	PricePredictions      HubPricePredictions  `json:"price_predictions"`
	// Leagues reports each saved league (FPL_MCP_LEAGUES); absent when none
	// are saved. LeagueOwnershipBasis explains every league_ownership field.
	Leagues              []HubLeague `json:"leagues,omitempty"`
	LeagueOwnershipBasis string      `json:"league_ownership_basis,omitempty"`
	PoweredBy            string      `json:"powered_by"`
}

// HubSeasonSummary is the manager's season so far.
//
// TotalPoints and AvgPointsPerGW are net of transfer hits, so they agree with
// manager_status.total_points and FPL's own table. Until issue #44 both were
// gross, so a manager with three -4 hits read 12 points better here than in
// manager_status. GrossPoints and TransferCostTotal show the difference,
// and GameweekBreakdown shows where it came from.
type HubSeasonSummary struct {
	TotalPoints       int           `json:"total_points"` // net of hits, matches manager_status.total_points
	GameweeksPlayed   int           `json:"gameweeks_played"`
	GrossPoints       int           `json:"gross_points"`        // before hits: the sum of each gameweek's score
	TransferCostTotal int           `json:"transfer_cost_total"` // gross_points minus total_points
	GameweekBreakdown []HubGWPoints `json:"gameweek_breakdown"`
	AvgPointsPerGW    float64       `json:"avg_points_per_gw"` // net, total_points / gameweeks_played
	BestGameweek      *HubGWResult  `json:"best_gameweek"`
	WorstGameweek     *HubGWResult  `json:"worst_gameweek"`
	ChipsUsed         []HubChipUsed `json:"chips_used"`
	ChipsRemaining    []string      `json:"chips_remaining"`
	HalfSeason        string        `json:"half_season"`
}

// HubGWPoints is one gameweek of the season summary's breakdown.
type HubGWPoints struct {
	GW           int `json:"gw"`
	Points       int `json:"points"`
	TransferCost int `json:"transfer_cost"`
	NetPoints    int `json:"net_points"`
}

type HubGWResult struct {
	GW     int `json:"gw"`
	Points int `json:"points"`
}

type HubChipUsed struct {
	Chip     string  `json:"chip"`
	Gameweek int     `json:"gameweek"`
	Note     *string `json:"note,omitempty"`
}

type HubSquadEntry struct {
	Slot          int     `json:"slot"`
	Starter       bool    `json:"starter"`
	ElementID     int     `json:"element_id"`
	Name          string  `json:"name"`
	Team          string  `json:"team"`
	TeamFullName  string  `json:"team_full_name"`
	Position      string  `json:"position"`
	Cost          float64 `json:"cost"`                     // market price
	PurchasePrice float64 `json:"purchase_price,omitempty"` // set when the transfer history is available
	SellingPrice  float64 `json:"selling_price,omitempty"`  // set when the transfer history is available
	Form          float64 `json:"form"`
	PointsPerGame float64 `json:"points_per_game"`
	// EPNext is FPL's raw ep_next. Deprecated: in 2026-27 FPL sets it equal
	// to form, so it is not a projection. Kept for one release; use
	// ProjectedPoints.
	EPNext          float64  `json:"ep_next"`
	ProjectedPoints float64  `json:"projected_points"` // next-gameweek projection; see nextGameweekProjectionBasis
	TotalPoints     int      `json:"total_points"`
	ICTIndex        float64  `json:"ict_index"`
	IsCaptain       bool     `json:"is_captain"`
	IsViceCaptain   bool     `json:"is_vice_captain"`
	Opponent        string   `json:"opponent"`
	Venue           string   `json:"venue"`
	FDR             *float64 `json:"fdr"`     // blended, see fdr_basis
	FDRRaw          *int     `json:"fdr_raw"` // FPL's own 1-5
	CaptainScore    float64  `json:"captain_score"`
	Status          string   `json:"status"`
	Minutes         int      `json:"minutes"`
	SelectedByPct   float64  `json:"selected_by_pct"`
	// LeagueOwnership is how the manager's rivals in the saved leagues hold
	// this player; set only when leagues are saved.
	LeagueOwnership *LeagueOwnership `json:"league_ownership,omitempty"`
}

// HubBenchEntry is one player in the suggested bench order.
type HubBenchEntry struct {
	// Slot is the suggested position, 12-15.
	Slot int `json:"slot"`
	// CurrentSlot is where the manager has this player now.
	CurrentSlot     int     `json:"current_slot"`
	ElementID       int     `json:"element_id"`
	Name            string  `json:"name"`
	Position        string  `json:"position"`
	ProjectedPoints float64 `json:"projected_points"`
}

// suggestBenchOrder recommends an auto-sub priority for the bench (slots
// 12-15) by projected points.
//
// FPL requires the bench goalkeeper in slot 12, so it stays there whatever its
// projection. Outfield players follow in descending projected_points, since
// the first outfield bench player who played is the first one subbed on.
// Equal projections keep the manager's own relative order.
//
// This used to sort on ep_next, which FPL sets equal to form in 2026-27
// (issue #42), so a regular starter on a cold run sank down the bench.
func suggestBenchOrder(squad []HubSquadEntry) []HubBenchEntry {
	var keepers, outfield []HubSquadEntry
	for _, s := range squad {
		if s.Starter {
			continue
		}
		if s.Position == "GKP" {
			keepers = append(keepers, s)
		} else {
			outfield = append(outfield, s)
		}
	}
	// Start from the manager's order so the stable sort below preserves it
	// for ties.
	slices.SortStableFunc(outfield, func(a, b HubSquadEntry) int { return a.Slot - b.Slot })
	slices.SortStableFunc(outfield, func(a, b HubSquadEntry) int {
		switch {
		case a.ProjectedPoints > b.ProjectedPoints:
			return -1
		case a.ProjectedPoints < b.ProjectedPoints:
			return 1
		default:
			return 0
		}
	})

	ordered := append(keepers, outfield...)
	out := make([]HubBenchEntry, len(ordered))
	for i, s := range ordered {
		out[i] = HubBenchEntry{
			Slot: 12 + i, CurrentSlot: s.Slot, ElementID: s.ElementID,
			Name: s.Name, Position: s.Position,
			ProjectedPoints: s.ProjectedPoints,
		}
	}
	return out
}

type HubSquadHealth struct {
	InjuredOrDoubtful   []HubInjuredEntry      `json:"injured_or_doubtful"`
	PoorFormStarters    []HubPoorFormEntry     `json:"poor_form_starters"`
	ToughFixturesThisGW []HubToughFixtureEntry `json:"tough_fixtures_this_gw"`
}

type HubInjuredEntry struct {
	Name      string `json:"name"`
	ElementID int    `json:"element_id"`
	Status    string `json:"status"`
}

type HubPoorFormEntry struct {
	Name      string  `json:"name"`
	ElementID int     `json:"element_id"`
	Form      float64 `json:"form"`
}

type HubToughFixtureEntry struct {
	Name      string   `json:"name"`
	ElementID int      `json:"element_id"`
	Opponent  string   `json:"opponent"`
	FDR       *float64 `json:"fdr"`
}

type HubPriceRisk struct {
	Name         string `json:"name"`
	ElementID    int    `json:"element_id"`
	NetTransfers int    `json:"net_transfers"`
	Risk         string `json:"risk"`
}

type HubFixtureOutlook struct {
	TeamsByDifficulty []TeamOutlook  `json:"teams_by_difficulty"`
	PlayersToTarget   []TargetPlayer `json:"players_to_target"`
}

type HubPricePredictions struct {
	LikelyRisers  []PriceMove `json:"likely_risers"`
	LikelyFallers []PriceMove `json:"likely_fallers"`
}

// ManagerHub runs a manager's full intelligence report: auto-detected
// status (bank, free transfers, chips) drives transfer suggestions, and
// every other team-scoped algorithm runs in parallel against the same
// gameweek's bootstrap and fixtures.
//
// Three sequential stages, each internally parallel: the second stage
// needs current_gw from the first, and the third needs free_transfers/bank
// from the second, so each stage's calls only run concurrently with each
// other, not across stages:
//
//  1. bootstrap + fixtures
//  2. manager status + this gameweek's picks + season history
//  3. captain picks, transfer suggestions, differentials, fixture outlook,
//     price predictions
func (e *Engine) ManagerHub(ctx context.Context, teamID int, gameweeksAhead int) (*ManagerHubResult, error) {
	var bootstrap *fpl.Bootstrap
	var fixtures []fpl.Fixture
	{
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() (err error) { bootstrap, err = e.client.Bootstrap(gctx); return })
		g.Go(func() (err error) { fixtures, err = e.client.Fixtures(gctx); return })
		if err := g.Wait(); err != nil {
			return nil, err
		}
	}
	currentGW := bootstrap.CurrentGameweek()
	nextGW := bootstrap.NextGameweek()

	var mgrStatus *fpl.ManagerStatus
	var picks *fpl.TeamPicks
	var history *fpl.TeamHistory
	{
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() (err error) { mgrStatus, err = e.client.ManagerStatus(gctx, teamID, bootstrap); return })
		g.Go(func() (err error) { picks, err = e.client.TeamPicks(gctx, teamID, currentGW); return })
		g.Go(func() (err error) { history, err = e.client.TeamHistory(gctx, teamID); return })
		if err := g.Wait(); err != nil {
			return nil, err
		}
	}

	var captainResult *CaptainResult
	var diffResult *DifferentialResult
	var fixtureResult *FixtureOutlookResult
	var priceResult *PriceResult
	var field *RivalField
	{
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error { field = e.LeagueField(gctx, teamID); return nil }) // best-effort, nil without saved leagues
		g.Go(func() (err error) { captainResult, err = e.CaptainPicks(gctx, &nextGW, 5); return })
		g.Go(func() (err error) { diffResult, err = e.Differentials(gctx, 10, &nextGW, 10); return })
		g.Go(func() (err error) { fixtureResult, err = e.FixtureOutlook(gctx, gameweeksAhead, ""); return })
		g.Go(func() (err error) { priceResult, err = e.PricePredictions(gctx, 0); return })
		if err := g.Wait(); err != nil {
			return nil, err
		}
	}

	// Squad value from history: FPL's history "value" is total team value
	// (squad + bank) at market prices as of the latest recorded gameweek.
	// It overstates the budget for any player who has risen since purchase,
	// so the budget below uses selling prices whenever they are available.
	var squadValue, bank float64
	season := history.Current
	if len(season) > 0 {
		latest := season[len(season)-1]
		apiTotalValue := float64(latest.Value) / 10
		bank = float64(latest.Bank) / 10
		squadValue = Round(apiTotalValue-bank, 1)
	}

	playersByID := make(map[int]*fpl.Player, len(bootstrap.Elements))
	for i := range bootstrap.Elements {
		playersByID[bootstrap.Elements[i].ID] = &bootstrap.Elements[i]
	}
	teams := teamsByID(bootstrap)
	fixtureMap := buildFixtureMap(fixtures, nextGW, teams)
	// The next gameweek's fixtures in the integer-FDR form the projection
	// uses, and each club's games played for the starts share.
	nextGWWindow := buildProjectionWindow(fixtures, nextGW, 1)
	gamesPlayed := teamGamesPlayed(fixtures)

	squadPlayers := make([]*fpl.Player, 0, len(picks.Picks))
	for _, pick := range picks.Picks {
		if p := playersByID[pick.Element]; p != nil {
			squadPlayers = append(squadPlayers, p)
		}
	}
	selling := e.squadSellingPrices(ctx, teamID, squadPlayers)
	totalBudget, budgetNote := Round(squadValue+bank, 1), marketPriceNote
	var squadSellingValue float64
	if selling != nil {
		squadSellingValue = float64(sellingValueTenths(selling)) / 10
		totalBudget, budgetNote = Round(squadSellingValue+bank, 1), sellingPriceNote
	}

	squad := make([]HubSquadEntry, 0, len(picks.Picks))
	for _, pick := range picks.Picks {
		p := playersByID[pick.Element]
		if p == nil {
			continue
		}
		team := teams[p.Team]
		playerFixtures := fixtureMap[p.Team]
		captainScore := e.scorePlayer(p, playerFixtures)

		var opponentStr, venue string
		var fdr *float64
		var fdrRaw *int
		if len(playerFixtures) > 0 {
			parts := make([]string, 0, len(playerFixtures))
			for _, f := range playerFixtures {
				v := "A"
				if f.IsHome {
					v = "H"
				}
				parts = append(parts, fmt.Sprintf("%s(%s)", shortName(teams[f.Opponent]), v))
			}
			opponentStr = strings.Join(parts, ", ")
			if playerFixtures[0].IsHome {
				venue = "Home"
			} else {
				venue = "Away"
			}
			first := playerFixtures[0].FDR
			fdr = &first
			raw := playerFixtures[0].RawFDR
			fdrRaw = &raw
		} else {
			opponentStr = "?"
			venue = "?"
		}

		status := p.Status
		if status == "" {
			status = "a"
		}
		sp := selling[p.ID]
		squad = append(squad, HubSquadEntry{
			PurchasePrice: float64(sp.PurchaseTenths) / 10, SellingPrice: float64(sp.SellingTenths) / 10,
			Slot: pick.Position, Starter: pick.Position <= 11, ElementID: p.ID,
			Name: p.WebName, Team: shortName(team), TeamFullName: fullName(team),
			Position: Position(p.ElementType), Cost: float64(p.NowCost) / 10,
			Form: p.Form.Float(), PointsPerGame: p.PointsPerGame.Float(), EPNext: p.EPNext.Float(),
			ProjectedPoints: projectNextGameweek(p, nextGWWindow[p.Team], gamesPlayed[p.Team]),
			TotalPoints:     p.TotalPoints, ICTIndex: p.ICTIndex.Float(),
			IsCaptain: pick.IsCaptain, IsViceCaptain: pick.IsViceCaptain,
			Opponent: opponentStr, Venue: venue, FDR: fdr, FDRRaw: fdrRaw, CaptainScore: captainScore,
			Status: status, Minutes: p.Minutes, SelectedByPct: p.SelectedByPercent.Float(),
		})
	}

	numStarters := 0
	for _, s := range squad {
		if s.Starter {
			numStarters++
		}
	}

	injured := make([]HubInjuredEntry, 0)
	poorForm := make([]HubPoorFormEntry, 0)
	toughFixtures := make([]HubToughFixtureEntry, 0)
	priceRisks := make([]HubPriceRisk, 0)
	for _, s := range squad {
		if InjuryStatuses[s.Status] {
			injured = append(injured, HubInjuredEntry{Name: s.Name, ElementID: s.ElementID, Status: s.Status})
		}
		if s.Starter && s.Form <= 2.0 {
			poorForm = append(poorForm, HubPoorFormEntry{Name: s.Name, ElementID: s.ElementID, Form: s.Form})
		}
		if s.Starter && s.FDR != nil && *s.FDR >= 4 {
			toughFixtures = append(toughFixtures, HubToughFixtureEntry{Name: s.Name, ElementID: s.ElementID, Opponent: s.Opponent, FDR: s.FDR})
		}
		if p := playersByID[s.ElementID]; p != nil {
			net := p.TransfersInEvent - p.TransfersOutEvent
			if net < -50_000 {
				priceRisks = append(priceRisks, HubPriceRisk{Name: s.Name, ElementID: s.ElementID, NetTransfers: net, Risk: "Likely to fall"})
			}
		}
	}

	// Net is the official total: gross scores minus each week's hit cost,
	// the same figure as FPL's running total_points.
	grossPoints, transferCostTotal := 0, 0
	breakdown := make([]HubGWPoints, 0, len(season))
	for _, gw := range season {
		grossPoints += gw.Points
		transferCostTotal += gw.EventTransfersCost
		breakdown = append(breakdown, HubGWPoints{
			GW: gw.Event, Points: gw.Points, TransferCost: gw.EventTransfersCost,
			NetPoints: gw.Points - gw.EventTransfersCost,
		})
	}
	totalPoints := grossPoints - transferCostTotal
	// Best and worst use the gameweek score FPL shows, before hits, so a
	// week's ranking doesn't depend on transfers made for later weeks.
	var bestGW, worstGW *HubGWResult
	if len(season) > 0 {
		best, worst := season[0], season[0]
		for _, gw := range season[1:] {
			if gw.Points > best.Points {
				best = gw
			}
			if gw.Points < worst.Points {
				worst = gw
			}
		}
		bestGW = &HubGWResult{GW: best.Event, Points: best.Points}
		worstGW = &HubGWResult{GW: worst.Event, Points: worst.Points}
	}
	avgPointsPerGW := 0.0
	if len(season) > 0 {
		avgPointsPerGW = Round(float64(totalPoints)/float64(len(season)), 1)
	}
	halfSeason := "first"
	if currentGW > halfwayGW {
		halfSeason = "second"
	}
	chipsUsed := make([]HubChipUsed, 0, len(history.Chips))
	for _, ch := range history.Chips {
		entry := HubChipUsed{Chip: ch.Name, Gameweek: ch.Event}
		if currentGW > halfwayGW && ch.Event <= halfwayGW {
			note := "first half — has reset"
			entry.Note = &note
		}
		chipsUsed = append(chipsUsed, entry)
	}

	// Suggest a replacement for every flagged player, not only the worst-value
	// one the free-transfer count allows. This runs after the health check
	// because it depends on what was flagged.
	flagged := playersNeedingReplacement(squad)
	transferResult, err := e.TransferSuggestionsIncluding(ctx, teamID, mgrStatus.FreeTransfers, mgrStatus.Bank, flagged)
	if err != nil {
		return nil, err
	}

	var transferSuggestions []TransferSuggestion
	if tr, ok := transferResult.(*TransferSuggestionsResult); ok {
		transferSuggestions = tr.TransferSuggestions
	}
	if transferSuggestions == nil {
		transferSuggestions = []TransferSuggestion{}
	}

	// Differentials are found across the whole game, so flag those from a
	// club this squad already holds three of, and rank them last (#43).
	diffTargets := flagDifferentialClubLimits(diffResult.Differentials, squadPlayers, playersByID, teams)
	if len(diffTargets) > 10 {
		diffTargets = diffTargets[:10]
	}
	teamsByDifficulty := fixtureResult.TeamsByDifficulty
	if len(teamsByDifficulty) > 10 {
		teamsByDifficulty = teamsByDifficulty[:10]
	}
	likelyRisers := priceResult.LikelyRisers
	if len(likelyRisers) > 5 {
		likelyRisers = likelyRisers[:5]
	}
	likelyFallers := priceResult.LikelyFallers
	if len(likelyFallers) > 5 {
		likelyFallers = likelyFallers[:5]
	}

	choice := captainChoice(squad, playersByID)
	captainPicks := captainResult.Picks
	if basis := field.Basis(); basis != "" {
		for i := range squad {
			squad[i].LeagueOwnership = field.Ownership(squad[i].ElementID)
		}
		// Annotate a copy, so the slice CaptainPicks returned is left as is.
		captainPicks = append([]CaptainPick(nil), captainPicks...)
		field.annotateCaptainPicks(captainPicks)
		field.annotateTransfers(transferSuggestions)
	}

	return &ManagerHubResult{
		Leagues: e.hubLeagues(ctx, field, bootstrap, squad, choice), LeagueOwnershipBasis: field.Basis(),
		TeamID: teamID, Gameweek: currentGW, CurrentGameweek: currentGW, PlanningGameweek: nextGW, PreppingFor: fmt.Sprintf("GW%d", nextGW), GameweekStatus: fpl.StatusAt(bootstrap, e.Now()),
		ManagerStatus: mgrStatus, SquadValue: squadValue, Bank: bank, TotalBudget: totalBudget,
		SquadSellingValue: squadSellingValue, BudgetNote: budgetNote,
		SeasonSummary: HubSeasonSummary{
			TotalPoints: totalPoints, GameweeksPlayed: len(season), AvgPointsPerGW: avgPointsPerGW,
			GrossPoints: grossPoints, TransferCostTotal: transferCostTotal, GameweekBreakdown: breakdown,
			BestGameweek: bestGW, WorstGameweek: worstGW, ChipsUsed: chipsUsed,
			ChipsRemaining: mgrStatus.ChipsRemaining, HalfSeason: halfSeason,
		},
		SquadSize: len(squad), SquadValid: numStarters == 11, NumStarters: numStarters, NumBench: len(squad) - numStarters,
		Squad: squad, SuggestedBenchOrder: suggestBenchOrder(squad), FDRBasis: fdrBasis,
		SuggestedLineup: e.hubSuggestedLineup(picks.Picks, playersByID, nextGWWindow, fixtureMap, gamesPlayed, teams), ProjectedPointsBasis: nextGameweekProjectionBasis,
		SquadHealth: HubSquadHealth{
			InjuredOrDoubtful: injured, PoorFormStarters: poorForm, ToughFixturesThisGW: toughFixtures,
		},
		CaptainRecommendation: captainPicks,
		CaptainSignalNote:     captainSignalNote(squad),
		CaptainChoice:         choice,
		TransferSuggestions:   transferSuggestions,
		DifferentialTargets:   diffTargets,
		FixtureOutlook:        HubFixtureOutlook{TeamsByDifficulty: teamsByDifficulty, PlayersToTarget: fixtureResult.PlayersToTarget},
		PriceDropRisks:        priceRisks,
		PricePredictions:      HubPricePredictions{LikelyRisers: likelyRisers, LikelyFallers: likelyFallers},
		PoweredBy:             "FPL Intelligence — github.com/fantasypl/mcp",
	}, nil
}
