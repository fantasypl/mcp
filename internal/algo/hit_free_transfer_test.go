package algo

import (
	"context"
	"strings"
	"testing"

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

// AnalyzeHitForTeam reads the logged-in manager's own transfer state: a free
// transfer left (or an unlimited chip) costs nothing, a used one costs 4.
func TestAnalyzeHitForTeamUsesMyTeamTransferState(t *testing.T) {
	two, one := 2, 1
	cases := []struct {
		name      string
		transfers fpl.MyTeamTransfers
		wantCost  int
	}{
		{"one free, none made", fpl.MyTeamTransfers{Limit: &one, Made: 0}, 0},
		{"one free, already made one", fpl.MyTeamTransfers{Limit: &one, Made: 1}, -4},
		{"two free, one made", fpl.MyTeamTransfers{Limit: &two, Made: 1}, 0},
		{"two free, both made", fpl.MyTeamTransfers{Limit: &two, Made: 2}, -4},
		{"unlimited chip", fpl.MyTeamTransfers{Limit: nil, Made: 3}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newEngineWithSquadAndHistory(t, "midseason")
			mt := squad1MyTeam(t, e)
			mt.Transfers = tc.transfers
			e.MyTeamSource = &fakeMyTeam{entry: syntheticTeamID, team: mt}

			got, err := e.AnalyzeHitForTeam(context.Background(), syntheticTeamID, 411, 426, 5)
			if err != nil {
				t.Fatal(err)
			}
			if got.Analysis.HitCost != tc.wantCost {
				t.Errorf("hit_cost = %d, want %d", got.Analysis.HitCost, tc.wantCost)
			}
			if got.Analysis.HitCostBasis != "fpl_my_team" {
				t.Errorf("hit_cost_basis = %q, want fpl_my_team", got.Analysis.HitCostBasis)
			}
			if free := tc.wantCost == 0; got.Analysis.FreeTransfer != free {
				t.Errorf("free_transfer = %v, want %v", got.Analysis.FreeTransfer, free)
			}
		})
	}
}

// Public data cannot show transfers made since the last deadline, and its
// free-transfer estimate is never below 1, so without the manager's own login
// the paid cost stays and the result says it was assumed.
func TestAnalyzeHitForTeamAssumesPaidTransferWithoutOwnLogin(t *testing.T) {
	for name, src := range map[string]MyTeamSource{
		"no login":      nil,
		"other manager": &fakeMyTeam{entry: syntheticTeamID + 1},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEngineWithSquadAndHistory(t, "midseason")
			e.MyTeamSource = src
			got, err := e.AnalyzeHitForTeam(context.Background(), syntheticTeamID, 411, 426, 5)
			if err != nil {
				t.Fatal(err)
			}
			if got.Analysis.HitCost != -4 || got.Analysis.FreeTransfer {
				t.Errorf("hit_cost = %d, free_transfer = %v; want -4 and false", got.Analysis.HitCost, got.Analysis.FreeTransfer)
			}
			if got.Analysis.HitCostBasis != "assumed_paid_transfer" {
				t.Errorf("hit_cost_basis = %q, want assumed_paid_transfer", got.Analysis.HitCostBasis)
			}
		})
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
