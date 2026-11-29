package algo

import (
	"math"
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Tool bug 20: optimal_transfers and is_hit_worth_it projected Haaland at
// 18.7 over five gameweeks (3.7 a game) on a PPG of 6.5, because their base
// rate was weighted to form. Every projection now shares pick_xi's basis.
func TestFiveGameweekProjectionMatchesPickXIBasis(t *testing.T) {
	// A regular starter on a cold run: form 2.0, PPG 6.5.
	p := &fpl.Player{ID: 1, Team: 1, Status: "a", Starts: 10, Form: numOf(2.0), PointsPerGame: numOf(6.5)}
	var fixtures []projectionFixture
	sumNext := 0.0
	for gw := 12; gw < 17; gw++ {
		f := projectionFixture{Gameweek: gw, FDR: 3, IsHome: gw%2 == 0, TeamGames: 10}
		fixtures = append(fixtures, f)
		sumNext += projectNextGameweek(p, []projectionFixture{f}, 10)
	}
	got := projectExpectedPoints(p, fixtures)
	if math.Abs(got-sumNext) > 0.05 {
		t.Errorf("5-GW projection %v, want the sum of pick_xi's per-GW projections %v", got, sumNext)
	}
	if perGW := got / 5; perGW < 6 {
		t.Errorf("per-gameweek projection %v for a PPG 6.5 starter; want about 6.5, not dragged down by form 2.0", perGW)
	}
}

// buildProjectionWindow records each club's finished games, so the starts
// share is the same whichever projection reads it.
func TestProjectionWindowCarriesTeamGames(t *testing.T) {
	fixtures := []fpl.Fixture{
		{TeamH: 1, TeamA: 2, Event: ptr(1), Finished: true},
		{TeamH: 2, TeamA: 1, Event: ptr(2), Finished: true},
		{TeamH: 1, TeamA: 3, Event: ptr(3)},
	}
	w := buildProjectionWindow(fixtures, 3, 1)
	if got := w[1][0].TeamGames; got != 2 {
		t.Errorf("team 1 games = %d, want 2", got)
	}
	if got := w[3][0].TeamGames; got != 0 {
		t.Errorf("team 3 games = %d, want 0", got)
	}
}
