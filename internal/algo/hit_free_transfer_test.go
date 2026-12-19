package algo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fantasypl/mcp/internal/fpl"
)

// A paid transfer keeps the -4 cost, so the public AnalyzeHit output does not
// change for callers that pass no team.
func TestAnalyzeHitChargesFourPoints(t *testing.T) {
	e := newEngine(t, "midseason")
	got, err := e.AnalyzeHit(context.Background(), 411, 426, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got.Analysis.HitCost != -4 || got.Analysis.FreeTransfer {
		t.Errorf("hit_cost = %d, free_transfer = %v; want -4 and false", got.Analysis.HitCost, got.Analysis.FreeTransfer)
	}
	if want := Round(got.Analysis.ProjectedGain-4, 2); got.Analysis.NetAfterHit != want {
		t.Errorf("net_after_hit = %v, want %v", got.Analysis.NetAfterHit, want)
	}
}

// With a free transfer the same move costs nothing, so the net gain equals the
// projected gain and the verdict no longer talks about a -4 hit.
func TestAnalyzeHitWithFreeTransferCostsNothing(t *testing.T) {
	e := newEngine(t, "midseason")
	got, err := e.analyzeHit(context.Background(), 411, 426, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := got.Analysis
	if a.HitCost != 0 || !a.FreeTransfer {
		t.Errorf("hit_cost = %d, free_transfer = %v; want 0 and true", a.HitCost, a.FreeTransfer)
	}
	if a.NetAfterHit != a.ProjectedGain {
		t.Errorf("net_after_hit = %v, want the projected gain %v", a.NetAfterHit, a.ProjectedGain)
	}
	if strings.Contains(got.Verdict, "-4") {
		t.Errorf("verdict mentions a -4 hit for a free transfer: %q", got.Verdict)
	}
}

// AnalyzeHitForTeam picks the cost from the manager's free transfers.
func TestAnalyzeHitForTeamHonoursFreeTransfers(t *testing.T) {
	b := loadJSON[*fpl.Bootstrap](t, testdataPath("bootstrap_midseason.json"))
	c := NewStubClient(b, loadJSON[[]fpl.Fixture](t, testdataPath("fixtures.json")))
	c.SetTeamPicks(syntheticTeamID, 1, loadJSON[*fpl.TeamPicks](t, testdataPath("picks_squad1.json")))
	c.SetHistory(syntheticTeamID, loadJSON[*fpl.TeamHistory](t, testdataPath("history_squad1.json")))
	c.SetTransfers(syntheticTeamID, squad1Transfers)
	e := NewEngine(c)
	e.Now = func() time.Time { return goldenClock }

	status, err := c.ManagerStatus(context.Background(), syntheticTeamID, b)
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.AnalyzeHitForTeam(context.Background(), syntheticTeamID, 426, 411, 5)
	if err != nil {
		t.Fatal(err)
	}
	wantCost := -4
	if status.FreeTransfers > 0 {
		wantCost = 0
	}
	if got.Analysis.HitCost != wantCost {
		t.Errorf("hit_cost = %d with %d free transfers, want %d", got.Analysis.HitCost, status.FreeTransfers, wantCost)
	}
}

func TestFreeTransferVerdictBands(t *testing.T) {
	out := &fpl.Player{WebName: "Out"}
	in := &fpl.Player{WebName: "In"}
	cases := []struct {
		gain       float64
		wantConf   string
		wantSubstr string
	}{
		{6, "high", "Use the free transfer"},
		{2, "medium", "Reasonable"},
		{0.5, "low", "Marginal"},
		{-1, "low", "Bank it"},
	}
	for _, tc := range cases {
		conf, verdict := freeTransferVerdict(out, in, tc.gain, 5, tc.gain > 0)
		if conf != tc.wantConf || !strings.Contains(verdict, tc.wantSubstr) {
			t.Errorf("gain %v: got %q %q, want %q containing %q", tc.gain, conf, verdict, tc.wantConf, tc.wantSubstr)
		}
	}
}
