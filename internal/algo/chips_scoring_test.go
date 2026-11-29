package algo

import (
	"context"
	"math"
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Tool bug 6: without a Wildcard, Bench Boost scored a gameweek by
// league-wide fixture difficulty, so every week came out at 37.6-39.2. It
// now scores the bench's own projected points that week.
func TestBenchBoostScoresTheBenchProjection(t *testing.T) {
	bench := []*fpl.Player{{ID: 1, Team: 1}, {ID: 2, Team: 2}, {ID: 3, Team: 3}, {ID: 4, Team: 4}}
	strong := &gwChipStats{projected: map[int]float64{1: 5, 2: 4, 3: 3, 4: 2}}
	weak := &gwChipStats{projected: map[int]float64{1: 5, 2: 0, 3: 0, 4: 1}} // two bench players blank

	if got := scoreBBForGW(strong, bench, false); math.Abs(got-14) > 1e-9 {
		t.Errorf("strong week = %v, want 14 (the bench's projected points)", got)
	}
	if scoreBBForGW(weak, bench, false) >= scoreBBForGW(strong, bench, false) {
		t.Error("a week where two bench players blank must score below one where all four play")
	}
}

// A bench player whose club may get a double (a postponed fixture pending)
// earns half a second fixture.
func TestBenchBoostPredictedDoubleIsHalfAGame(t *testing.T) {
	bench := []*fpl.Player{{ID: 1, Team: 1}}
	stats := &gwChipStats{projected: map[int]float64{1: 4}, predictedDGWTeams: []int{1}}
	if got := scoreBBForGW(stats, bench, false); math.Abs(got-6) > 1e-9 {
		t.Errorf("score = %v, want 6 (4 plus half of 4)", got)
	}
}

// Tool bug 6: Free Hit scored 2.2-2.3 every week, from fixture variance.
// It now scores the points a one-week squad gains over the manager's best
// XI, so a week where several starters blank stands out.
func TestFreeHitScoresTheXIGain(t *testing.T) {
	e := newChipsEngine(t)
	b, _ := e.client.Bootstrap(context.Background())
	picks, _ := e.client.TeamPicks(context.Background(), 999001, 1)
	byID := map[int]*fpl.Player{}
	for i := range b.Elements {
		byID[b.Elements[i].ID] = &b.Elements[i]
	}
	var squad []*fpl.Player
	for _, pk := range picks.Picks {
		squad = append(squad, byID[pk.Element])
	}

	normal := &gwChipStats{projected: map[int]float64{}}
	for i := range b.Elements {
		normal.projected[b.Elements[i].ID] = b.Elements[i].PointsPerGame.Float()
	}
	blank := &gwChipStats{projected: map[int]float64{}}
	for id, v := range normal.projected {
		blank.projected[id] = v
	}
	// Five of the manager's players blank.
	for _, p := range squad[:5] {
		blank.projected[p.ID] = 0
	}
	n := scoreFHForGW(normal, squad, b.Elements)
	bl := scoreFHForGW(blank, squad, b.Elements)
	if n < 0 || bl <= n {
		t.Errorf("free hit gain: normal week %v, blank week %v; want blank week clearly higher", n, bl)
	}
}

// Tool bug 7: Triple Captain suggested a player from outside the squad
// with a lower captain_score than the squad's best option. It now ranks
// the squad only.
func TestTripleCaptainRanksTheSquadOnly(t *testing.T) {
	e := newChipsEngine(t)
	// The scenario manager played Triple Captain in GW1; give it back.
	e.client.(*StubClient).history[999001].Chips = nil
	got, err := e.ChipStrategy(context.Background(), 999001)
	if err != nil {
		t.Fatal(err)
	}
	picks, _ := e.client.TeamPicks(context.Background(), 999001, 1)
	inSquad := map[int]bool{}
	for _, pk := range picks.Picks {
		inSquad[pk.Element] = true
	}
	for _, r := range got.(*ChipStrategyResult).Recommendations {
		tc, ok := r.(*TCRecommendation)
		if !ok {
			continue
		}
		if tc.SuggestedCaptain == nil {
			t.Fatal("no suggested captain")
		}
		if !inSquad[tc.SuggestedCaptain.ID] {
			t.Errorf("suggested captain %s (%d) is not in the squad", tc.SuggestedCaptain.Name, tc.SuggestedCaptain.ID)
		}
		if tc.SuggestedCaptain.CaptainScore <= 0 {
			t.Errorf("suggested captain has no captain_score: %+v", tc.SuggestedCaptain)
		}
		return
	}
	t.Fatal("no Triple Captain recommendation")
}
