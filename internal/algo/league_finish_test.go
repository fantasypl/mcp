package algo

import (
	"context"
	"math"
	"testing"
)

// Tool request 16: league_analyzer reports the chance of finishing in the
// top N, not just of winning.
func TestSimulateLeagueFinishes(t *testing.T) {
	entries := []leagueSimEntry{
		{TotalPoints: 700, NetScores: []int{60, 55, 65, 58}, HasHistory: true},
		{TotalPoints: 690, NetScores: []int{50, 70, 40, 60}, HasHistory: true},
		{TotalPoints: 650, NetScores: []int{45, 50, 48, 52}, HasHistory: true},
		{TotalPoints: 600, NetScores: []int{40, 45, 50, 42}, HasHistory: true},
	}
	got := simulateLeagueFinishes(entries, 20, 42, 2)

	// The win column is exactly what simulateLeagueWinners reports.
	want := simulateLeagueWinners(entries, 20, 42)
	for i := range want {
		if got.Win[i] != want[i] {
			t.Errorf("win[%d] = %v, want %v", i, got.Win[i], want[i])
		}
	}
	sumTopN, sumRank := 0.0, 0.0
	for i := range entries {
		if got.TopN[i] < got.Win[i] {
			t.Errorf("P(top 2) for %d = %v below P(win) %v", i, got.TopN[i], got.Win[i])
		}
		sumTopN += got.TopN[i]
		sumRank += got.ExpectedRank[i]
	}
	// Two places are handed out per simulation, so P(top 2) sums to 200%.
	if math.Abs(sumTopN-200) > 0.5 {
		t.Errorf("P(top 2) sums to %v, want 200", sumTopN)
	}
	// Expected ranks sum to 1+2+3+4.
	if math.Abs(sumRank-10) > 0.05 {
		t.Errorf("expected ranks sum to %v, want 10", sumRank)
	}
	if got.ExpectedRank[0] > got.ExpectedRank[3] {
		t.Errorf("leader's expected rank %v worse than last place's %v", got.ExpectedRank[0], got.ExpectedRank[3])
	}
}

// With no gameweeks left, the standings are final.
func TestSimulateLeagueFinishesWhenOver(t *testing.T) {
	entries := []leagueSimEntry{{TotalPoints: 700}, {TotalPoints: 650}, {TotalPoints: 600}}
	got := simulateLeagueFinishes(entries, 0, 1, 2)
	if got.TopN[0] != 100 || got.TopN[1] != 100 || got.TopN[2] != 0 {
		t.Errorf("top 2 = %v, want [100 100 0]", got.TopN)
	}
	if got.ExpectedRank[2] != 3 {
		t.Errorf("expected rank of last = %v, want 3", got.ExpectedRank[2])
	}
}

// End to end: every table row and the caller row carry the top-N figures.
func TestLeagueAnalyzerTopN(t *testing.T) {
	e := newLeagueEngine(t)
	got, err := e.AnalyzeLeagueWith(context.Background(), leagueScenarioID, LeagueOptions{TopN: 2})
	if err != nil {
		t.Fatal(err)
	}
	r := got.(*LeagueAnalysisResult)
	if r.TopN != 2 {
		t.Errorf("top_n = %d, want 2", r.TopN)
	}
	sum := 0.0
	for _, row := range r.WinProbabilities {
		if row.TopNProbability < row.WinProbability || row.ExpectedRank < 1 {
			t.Errorf("row %+v: top_n_probability below win_probability, or no expected_rank", row)
		}
		sum += row.TopNProbability
	}
	if n := min(2, len(r.WinProbabilities)); math.Abs(sum-float64(n)*100) > 1 {
		t.Errorf("top_n_probability sums to %v, want %d", sum, n*100)
	}
}
