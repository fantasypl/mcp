package algo

import (
	"context"
	"fmt"
	"slices"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Hit analysis answers a single question: is this transfer worth −4 points?
//
// Both players are projected over the next N gameweeks from a blend of recent
// form and season points-per-game, adjusted per fixture for difficulty and
// venue. If the projected gain clears 4 points, the hit pays for itself.
//
// Note this uses FPL's raw 1-5 difficulty rather than the strength-blended
// figure the captain model uses. The multiplier table below is calibrated
// against those integer ratings.

const (
	homeBoost   = 1.15 // home fixtures are worth ~15% more
	awayPenalty = 0.95 // away fixtures ~5% less
	hitCost     = -4

	// xpHorizonGWs is AnalyzeHit's default projection window, and also
	// optimal_squad/optimal_transfers' fixed lookahead for the same
	// projectExpectedPoints call — a product decision to keep squad
	// selection's objective on the same footing as hit analysis, not an
	// independently-tunable parameter.
	xpHorizonGWs = 5
)

// fdrMultiplier scales expected points by fixture difficulty.
var fdrMultiplier = map[int]float64{
	1: 1.30, // very easy
	2: 1.15, // easy
	3: 1.00, // average
	4: 0.85, // tough
	5: 0.70, // very tough
}

// projectionFixture is one upcoming fixture in the projection window.
type projectionFixture struct {
	Gameweek int
	FDR      int
	IsHome   bool
	Opponent int
	// TeamGames is how many games this fixture's team has finished this
	// season, the denominator of a player's starts share. It is the same
	// on every fixture of a team, and lets projectExpectedPoints use the
	// same base rate as projectNextGameweek without a second argument.
	TeamGames int
}

type HitResult struct {
	Error string `json:"error,omitempty"`

	Gameweek           int            `json:"gameweek,omitempty"`
	GameweeksProjected int            `json:"gameweeks_projected,omitempty"`
	PlayerOut          *PlayerSummary `json:"player_out,omitempty"`
	PlayerIn           *PlayerSummary `json:"player_in,omitempty"`
	Analysis           *HitAnalysis   `json:"analysis,omitempty"`
	Verdict            string         `json:"verdict,omitempty"`
	// Budget is set only when a team ID is given. See AnalyzeHitForTeam.
	Budget *HitBudget `json:"budget,omitempty"`
}

// HitBudget says whether the manager can afford the transfer: bank plus
// what FPL pays for the outgoing player, against the incoming player's
// market price.
type HitBudget struct {
	BankM                  float64 `json:"bank_m"`
	PlayerOutCostM         float64 `json:"player_out_cost_m"`                    // market price
	PlayerOutSellingPriceM float64 `json:"player_out_selling_price_m,omitempty"` // set when selling prices are known
	PlayerInCostM          float64 `json:"player_in_cost_m"`                     // market price
	AvailableM             float64 `json:"available_m,omitempty"`
	// Affordable is nil when the check could not run; Note says why.
	Affordable *bool   `json:"affordable,omitempty"`
	ShortfallM float64 `json:"shortfall_m,omitempty"`
	Note       string  `json:"note"`
}

type PlayerSummary struct {
	ID                      int             `json:"id"`
	Name                    string          `json:"name"`
	Team                    string          `json:"team"`
	Position                string          `json:"position"`
	Cost                    float64         `json:"cost"`
	Form                    float64         `json:"form"`
	PointsPerGame           float64         `json:"points_per_game"`
	TotalPoints             int             `json:"total_points"`
	Status                  string          `json:"status"`
	ExpectedPointsProjected float64         `json:"expected_points_projected"`
	Fixtures                []FixtureDetail `json:"fixtures"`
}

type FixtureDetail struct {
	Gameweek int    `json:"gameweek"`
	Opponent string `json:"opponent"`
	FDR      int    `json:"fdr"`
}

type HitAnalysis struct {
	PlayerOutExpectedPoints float64 `json:"player_out_expected_points"`
	PlayerInExpectedPoints  float64 `json:"player_in_expected_points"`
	ProjectedGain           float64 `json:"projected_gain"`
	HitCost                 int     `json:"hit_cost"`
	// FreeTransfer is true when the manager has a free transfer available, so
	// no points hit applies and HitCost is 0.
	FreeTransfer bool `json:"free_transfer,omitempty"`
	// HitCostBasis says where hit_cost came from, and is set only when a team
	// ID is given: "fpl_my_team" when the logged-in manager's own transfer
	// state was read, "assumed_paid_transfer" when it could not be, in which
	// case a free transfer is not accounted for.
	HitCostBasis string  `json:"hit_cost_basis,omitempty"`
	NetAfterHit  float64 `json:"net_after_hit"`
	HitWorthIt   bool    `json:"hit_worth_it"`
	Confidence   string  `json:"confidence"`
}

// buildProjectionWindow maps each team to its fixtures across the projection
// window, starting at startGW.
func buildProjectionWindow(fixtures []fpl.Fixture, startGW, numGWs int) map[int][]projectionFixture {
	target := make(map[int]bool, numGWs)
	for gw := startGW; gw < startGW+numGWs; gw++ {
		target[gw] = true
	}

	games := teamGamesPlayed(fixtures)
	out := make(map[int][]projectionFixture)
	for i := range fixtures {
		f := &fixtures[i]
		gw, ok := f.EventOf()
		if !ok || !target[gw] {
			continue
		}
		out[f.TeamH] = append(out[f.TeamH], projectionFixture{
			Gameweek: gw, FDR: f.TeamHDifficulty, IsHome: true, Opponent: f.TeamA, TeamGames: games[f.TeamH],
		})
		out[f.TeamA] = append(out[f.TeamA], projectionFixture{
			Gameweek: gw, FDR: f.TeamADifficulty, IsHome: false, Opponent: f.TeamH, TeamGames: games[f.TeamA],
		})
	}
	return out
}

// projectExpectedPoints estimates a player's return across the window:
// the sum, over its fixtures, of the same per-fixture estimate
// projectNextGameweek gives pick_xi and the hub (season points per game
// scaled by starts share, fixture difficulty, venue and availability).
//
// It used to start from a form-weighted rate (0.6 x form + 0.4 x points
// per game), so a 5-gameweek projection for a player on a cold run sat far
// below his points per game, and optimal_transfers disagreed with pick_xi
// about the same player (tool bug 20). Over the ten recorded gameweeks in
// testdata/backtest (GW29-38, players with 450+ minutes) the shared basis
// has a mean absolute error of 1.96 points per player-gameweek against
// 2.14 for the form blend, and is better in every one of the ten.
func projectExpectedPoints(p *fpl.Player, fixtures []projectionFixture) float64 {
	if len(fixtures) == 0 {
		return 0
	}
	return projectOver(p, fixtures, fixtures[0].TeamGames)
}

func buildPlayerSummary(p *fpl.Player, teamName string, fixtures []projectionFixture, expected float64, teams map[int]*fpl.Team) *PlayerSummary {
	sorted := slices.Clone(fixtures)
	slices.SortStableFunc(sorted, func(a, b projectionFixture) int { return a.Gameweek - b.Gameweek })

	details := make([]FixtureDetail, 0, len(sorted))
	for _, f := range sorted {
		venue := "A"
		if f.IsHome {
			venue = "H"
		}
		details = append(details, FixtureDetail{
			Gameweek: f.Gameweek,
			Opponent: fmt.Sprintf("%s(%s)", shortName(teams[f.Opponent]), venue),
			FDR:      f.FDR,
		})
	}

	status := p.Status
	if status == "" {
		status = "a"
	}

	return &PlayerSummary{
		ID:                      p.ID,
		Name:                    p.WebName,
		Team:                    teamName,
		Position:                Position(p.ElementType),
		Cost:                    float64(p.NowCost) / 10,
		Form:                    p.Form.Float(),
		PointsPerGame:           p.PointsPerGame.Float(),
		TotalPoints:             p.TotalPoints,
		Status:                  status,
		ExpectedPointsProjected: expected,
		Fixtures:                details,
	}
}

// AnalyzeHit projects both players over gameweeksAhead and reports whether the
// transfer justifies its cost. gameweeksAhead defaults to 5.
func (e *Engine) AnalyzeHit(ctx context.Context, playerOutID, playerInID, gameweeksAhead int) (*HitResult, error) {
	return e.analyzeHit(ctx, playerOutID, playerInID, gameweeksAhead, hitCost)
}

// analyzeHit is AnalyzeHit with the points cost of the transfer passed in:
// hitCost (-4) for a paid transfer, 0 when the manager has a free one.
func (e *Engine) analyzeHit(ctx context.Context, playerOutID, playerInID, gameweeksAhead, cost int) (*HitResult, error) {
	if gameweeksAhead <= 0 {
		gameweeksAhead = xpHorizonGWs
	}

	bootstrap, err := e.client.Bootstrap(ctx)
	if err != nil {
		return nil, err
	}
	fixtures, err := e.client.Fixtures(ctx)
	if err != nil {
		return nil, err
	}

	nextGW := bootstrap.NextGameweek()
	teams := teamsByID(bootstrap)

	byID := make(map[int]*fpl.Player, len(bootstrap.Elements))
	for i := range bootstrap.Elements {
		byID[bootstrap.Elements[i].ID] = &bootstrap.Elements[i]
	}

	playerOut, ok := byID[playerOutID]
	if !ok {
		return &HitResult{Error: fmt.Sprintf("Player with ID %d not found.", playerOutID)}, nil
	}
	playerIn, ok := byID[playerInID]
	if !ok {
		return &HitResult{Error: fmt.Sprintf("Player with ID %d not found.", playerInID)}, nil
	}

	window := buildProjectionWindow(fixtures, nextGW, gameweeksAhead)
	outFixtures := window[playerOut.Team]
	inFixtures := window[playerIn.Team]

	outExpected := projectExpectedPoints(playerOut, outFixtures)
	inExpected := projectExpectedPoints(playerIn, inFixtures)

	netGain := Round(inExpected-outExpected, 2)
	netAfterHit := Round(netGain+float64(cost), 2)
	worthIt := netAfterHit > 0

	var confidence, verdict string
	if cost == 0 {
		confidence, verdict = freeTransferVerdict(playerOut, playerIn, netGain, gameweeksAhead, worthIt)
	} else {
		confidence, verdict = hitVerdict(playerOut, playerIn, netGain, netAfterHit, gameweeksAhead, worthIt)
	}

	return &HitResult{
		Gameweek:           nextGW,
		GameweeksProjected: gameweeksAhead,
		PlayerOut:          buildPlayerSummary(playerOut, shortName(teams[playerOut.Team]), outFixtures, outExpected, teams),
		PlayerIn:           buildPlayerSummary(playerIn, shortName(teams[playerIn.Team]), inFixtures, inExpected, teams),
		Analysis: &HitAnalysis{
			PlayerOutExpectedPoints: outExpected,
			PlayerInExpectedPoints:  inExpected,
			ProjectedGain:           netGain,
			HitCost:                 cost,
			FreeTransfer:            cost == 0,
			NetAfterHit:             netAfterHit,
			HitWorthIt:              worthIt,
			Confidence:              confidence,
		},
		Verdict: verdict,
	}, nil
}

// hitVerdict grades the result into a confidence band and plain-English advice.
// The bands are deliberately conservative near the break-even point, where a
// free transfer next week is usually the better play.
func hitVerdict(out, in *fpl.Player, netGain, netAfterHit float64, gws int, worthIt bool) (string, string) {
	gain := FloatStr(netGain)
	net := FloatStr(netAfterHit)

	if worthIt {
		switch {
		case netAfterHit >= 8:
			return "high", fmt.Sprintf(
				"Strongly recommended. %s is projected to outscore %s by %s points over %d GWs. "+
					"Even after the -4 hit, you gain ~%s points.",
				in.WebName, out.WebName, gain, gws, net)
		case netAfterHit >= 4:
			return "medium-high", fmt.Sprintf(
				"Recommended. The projected gain of %s points comfortably covers the -4 hit, "+
					"leaving a net benefit of ~%s points.", gain, net)
		default:
			return "medium", fmt.Sprintf(
				"Marginal but positive. The projected gain of %s points just about covers the -4 hit "+
					"(net ~%s). Consider waiting if you have a free transfer coming.", gain, net)
		}
	}

	if netAfterHit >= -2 {
		return "low", fmt.Sprintf(
			"Not recommended, but close. The projected gain of %s points doesn't quite cover the -4 hit "+
				"(net ~%s). Wait for a free transfer if possible.", gain, net)
	}
	return "low", fmt.Sprintf(
		"Not worth it. %s is only projected to outscore %s by %s points over %d GWs. "+
			"After the -4 hit, you'd lose ~%s points.",
		in.WebName, out.WebName, gain, gws, FloatStr(-netAfterHit))
}

// freeTransferVerdict grades a transfer that costs no points. The bar is only
// whether the move gains anything, but a free transfer can also be banked for
// next week, so a tiny gain is not worth spending it on.
func freeTransferVerdict(out, in *fpl.Player, netGain float64, gws int, worthIt bool) (string, string) {
	gain := FloatStr(netGain)
	switch {
	case netGain >= 4:
		return "high", fmt.Sprintf(
			"Use the free transfer. %s is projected to outscore %s by %s points over %d GWs, with no points hit.",
			in.WebName, out.WebName, gain, gws)
	case worthIt && netGain >= 1.5:
		return "medium", fmt.Sprintf(
			"Reasonable use of the free transfer. %s is projected to outscore %s by %s points over %d GWs. "+
				"Weigh it against banking the transfer for next week.", in.WebName, out.WebName, gain, gws)
	case worthIt:
		return "low", fmt.Sprintf(
			"Marginal. The projected gain of %s points over %d GWs is small enough that banking the free transfer is a fair alternative.",
			gain, gws)
	}
	return "low", fmt.Sprintf(
		"Not worth using the free transfer. %s is not projected to outscore %s over %d GWs (%s points). Bank it.",
		in.WebName, out.WebName, gws, gain)
}

// AnalyzeHitForTeam is AnalyzeHit plus an affordability check against the
// manager's bank and the outgoing player's selling price. The projection
// itself is unchanged. When the team cannot be fetched, or the outgoing
// player is not in it, the budget block says so instead of failing the call.
// ownTransfers returns the transfer state from FPL's my-team endpoint when
// the login belongs to teamID, and nil when there is no login, it is another
// manager's, or the fetch fails.
func (e *Engine) ownTransfers(ctx context.Context, teamID int) *fpl.MyTeamTransfers {
	if e.MyTeamSource == nil {
		return nil
	}
	entry, err := e.MyTeamSource.MyEntry(ctx)
	if err != nil || entry != teamID {
		return nil
	}
	mt, err := e.MyTeamSource.MyTeam(ctx, entry)
	if err != nil || mt == nil {
		return nil
	}
	return &mt.Transfers
}

// Sources of the transfer cost in HitAnalysis.HitCostBasis.
const (
	hitCostFromMyTeam = "fpl_my_team"
	hitCostAssumed    = "assumed_paid_transfer"
)

// transferCost returns the points the move being analysed would cost, and
// where that came from. It is 0 only when the logged-in manager owns teamID
// and FPL's my-team endpoint shows a free transfer still unused (or an
// unlimited chip). Public data cannot see transfers made since the last
// deadline, and the free-transfer count it yields is only an estimate that is
// never below 1, so for any other team the paid cost is assumed.
func (e *Engine) transferCost(ctx context.Context, teamID int) (int, string) {
	mt := e.ownTransfers(ctx, teamID)
	if mt == nil {
		return hitCost, hitCostAssumed
	}
	t := myTeamTransferState(*mt)
	if t.Unlimited || t.Made < *t.FreeTransfers {
		return 0, hitCostFromMyTeam
	}
	return hitCost, hitCostFromMyTeam
}

func (e *Engine) AnalyzeHitForTeam(ctx context.Context, teamID, playerOutID, playerInID, gameweeksAhead int) (*HitResult, error) {
	cost, basis := e.transferCost(ctx, teamID)
	res, err := e.analyzeHit(ctx, playerOutID, playerInID, gameweeksAhead, cost)
	if err != nil || res.Error != "" {
		return res, err
	}
	res.Analysis.HitCostBasis = basis
	bootstrap, err := e.client.Bootstrap(ctx)
	if err != nil {
		return nil, err
	}
	var out, in *fpl.Player
	for i := range bootstrap.Elements {
		switch bootstrap.Elements[i].ID {
		case playerOutID:
			out = &bootstrap.Elements[i]
		case playerInID:
			in = &bootstrap.Elements[i]
		}
	}
	b := &HitBudget{
		PlayerOutCostM: float64(out.NowCost) / 10,
		PlayerInCostM:  float64(in.NowCost) / 10,
	}
	res.Budget = b

	status, err := e.client.ManagerStatus(ctx, teamID, bootstrap)
	if err != nil {
		b.Note = fmt.Sprintf("Could not fetch team %d, so affordability was not checked.", teamID)
		return res, nil
	}
	picks, err := e.client.TeamPicks(ctx, teamID, bootstrap.CurrentGameweek())
	if err != nil {
		b.Note = fmt.Sprintf("Could not fetch team %d's squad, so affordability was not checked.", teamID)
		return res, nil
	}
	if !slices.ContainsFunc(picks.Picks, func(p fpl.Pick) bool { return p.Element == playerOutID }) {
		b.Note = fmt.Sprintf("%s is not in team %d's squad, so affordability was not checked.", out.WebName, teamID)
		return res, nil
	}

	b.BankM = status.Bank
	outTenths := out.NowCost
	b.Note = marketPriceNote
	if sp, ok := e.squadSellingPrices(ctx, teamID, []*fpl.Player{out})[out.ID]; ok {
		outTenths = sp.SellingTenths
		b.PlayerOutSellingPriceM = float64(sp.SellingTenths) / 10
		b.Note = sellingPriceNote
	}
	available := RoundToInt(status.Bank*10) + outTenths
	b.AvailableM = float64(available) / 10
	b.Affordable = ptr(in.NowCost <= available)
	if !*b.Affordable {
		b.ShortfallM = float64(in.NowCost-available) / 10
	}
	return res, nil
}
