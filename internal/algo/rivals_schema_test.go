package algo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

// Tool bug 8: a differential haul against a rival who is ahead narrows
// the gap; it only widens a lead.
func TestRivalStrategyDifferentialWording(t *testing.T) {
	diff := []PlayerDetail{{Name: "Semenyo", Form: 7.5}}
	for _, tc := range []struct {
		gap  int
		want string
		not  string
	}{
		{gap: -20, want: "narrows the gap", not: "widens"},
		{gap: 15, want: "widens your lead", not: "narrows"},
		{gap: 0, want: "puts you ahead", not: "widens"},
	} {
		tips := buildRivalStrategy([]*RivalAnalysis{{ManagerName: "Rival", PointGap: tc.gap, YourDifferentials: diff}})
		joined := strings.Join(tips, " | ")
		if !strings.Contains(joined, tc.want) || strings.Contains(joined, "haul here "+tc.not) {
			t.Errorf("gap %d: tips %q, want %q", tc.gap, joined, tc.want)
		}
	}
}

// Tool bug 9: every rival has the same keys: chips_used is [] when no chip
// has been played, and recent_transfers and transfer_prediction are always
// present, null for rivals the extra fetch doesn't cover, with
// details_included saying which.
func TestRivalRowsHaveTheSameKeys(t *testing.T) {
	e := newRivalsEngine(t)
	got, err := e.RivalAnalysis(context.Background(), leagueScenarioID, rivalsUserTeamID)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	var out struct {
		Rivals       []map[string]any `json:"rivals"`
		YourPosition map[string]any   `json:"your_position"`
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	for _, r := range out.Rivals {
		for _, k := range []string{"chips_used", "gameweek_points", "recent_transfers", "transfer_prediction", "details_included"} {
			if _, ok := r[k]; !ok {
				t.Errorf("rival %v has no %s key", r["manager_name"], k)
			}
		}
		if r["chips_used"] == nil {
			t.Errorf("rival %v: chips_used is null, want []", r["manager_name"])
		}
	}
	if _, ok := out.YourPosition["chips_used"]; !ok {
		t.Error("your_position has no chips_used key")
	}
}

// Tool bug 9: a rival with every chip played has chips_remaining [], not
// null.
func TestLeagueChipsRemainingIsNeverNull(t *testing.T) {
	e := newChipsEngine(t)
	stub := e.client.(*StubClient)
	stub.SetLeague(777, &fpl.LeagueStandings{Standings: fpl.StandingsPage{Results: []fpl.LeagueEntry{
		{Entry: 999001, PlayerName: "Me", Rank: 1},
		{Entry: 999002, PlayerName: "Piyush", Rank: 2},
	}}})
	stub.SetHistory(999002, &fpl.TeamHistory{Chips: []fpl.ChipUsage{
		{Name: "bboost", Event: 1}, {Name: "3xc", Event: 2}, {Name: "freehit", Event: 3}, {Name: "wildcard", Event: 4},
	}})
	league := 777
	got, err := e.ChipStrategyWith(context.Background(), 999001, &league)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got.(*ChipStrategyResult).LeagueChips)
	if !strings.Contains(string(b), `"chips_remaining":[]`) {
		t.Errorf("league_chips = %s, want chips_remaining []", b)
	}
}

// Tool bug 12: "gameweek" meant the current gameweek in some tools and the
// planning gameweek in others. Each now also states both, with the same
// meaning everywhere.
func TestGameweekFieldsMeanTheSameEverywhere(t *testing.T) {
	ctx := context.Background()

	rivals := newRivalsEngine(t)
	rb, _ := rivals.client.Bootstrap(ctx)
	r, err := rivals.RivalAnalysis(ctx, leagueScenarioID, rivalsUserTeamID)
	if err != nil {
		t.Fatal(err)
	}
	rr := r.(*RivalAnalysisResult)
	if rr.CurrentGameweek != rb.CurrentGameweek() || rr.PlanningGameweek != rb.NextGameweek() {
		t.Errorf("rival_tracker: current %d planning %d, want %d and %d", rr.CurrentGameweek, rr.PlanningGameweek, rb.CurrentGameweek(), rb.NextGameweek())
	}

	league := newLeagueEngine(t)
	lb, _ := league.client.Bootstrap(ctx)
	l, err := league.AnalyzeLeague(ctx, leagueScenarioID)
	if err != nil {
		t.Fatal(err)
	}
	lr := l.(*LeagueAnalysisResult)
	if lr.CurrentGameweek != lb.CurrentGameweek() || lr.PlanningGameweek != lb.NextGameweek() {
		t.Errorf("league_analyzer: current %d planning %d, want %d and %d", lr.CurrentGameweek, lr.PlanningGameweek, lb.CurrentGameweek(), lb.NextGameweek())
	}

	chips := newChipsEngine(t)
	cb, _ := chips.client.Bootstrap(ctx)
	c, err := chips.ChipStrategy(ctx, 999001)
	if err != nil {
		t.Fatal(err)
	}
	cr := c.(*ChipStrategyResult)
	if cr.CurrentGameweek != cb.CurrentGameweek() || cr.PlanningGameweek != cb.NextGameweek() {
		t.Errorf("chip_strategy: current %d planning %d, want %d and %d", cr.CurrentGameweek, cr.PlanningGameweek, cb.CurrentGameweek(), cb.NextGameweek())
	}

	hub := hubEngine(t)
	hb, _ := hub.client.Bootstrap(ctx)
	h, err := hub.ManagerHub(ctx, syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if h.CurrentGameweek != hb.CurrentGameweek() || h.PlanningGameweek != hb.NextGameweek() {
		t.Errorf("fpl_manager_hub: current %d planning %d, want %d and %d", h.CurrentGameweek, h.PlanningGameweek, hb.CurrentGameweek(), hb.NextGameweek())
	}
}
