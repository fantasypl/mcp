package algo

import (
	"context"
	"math"
	"strings"
	"testing"
)

// Tool bug 21: optimal_transfers and optimal_squad left 10.9-15.1m unspent
// with nothing said about it. The best single upgrade the spare cash pays
// for is now shown as a follow-up.
func TestBestCashUpgrade(t *testing.T) {
	squad := []Candidate{
		{ID: 1, Position: 3, PriceTenths: 50, Club: 1, Value: 10},
		{ID: 2, Position: 3, PriceTenths: 60, Club: 2, Value: 20},
		{ID: 3, Position: 4, PriceTenths: 70, Club: 3, Value: 25},
	}
	pool := append(append([]Candidate{}, squad...),
		Candidate{ID: 10, Position: 3, PriceTenths: 150, Club: 4, Value: 40}, // +30 over ID 1 but costs 10.0m more
		Candidate{ID: 11, Position: 3, PriceTenths: 100, Club: 5, Value: 28}, // +18 over ID 1 for 5.0m
		Candidate{ID: 12, Position: 4, PriceTenths: 90, Club: 6, Value: 30},  // +5 over ID 3 for 2.0m
	)
	out, in, gain, ok := bestCashUpgrade(squad, pool, 60) // 6.0m to spend
	if !ok || out.ID != 1 || in.ID != 11 || math.Abs(gain-18) > 1e-9 {
		t.Errorf("upgrade = %d -> %d (+%v, ok %v), want 1 -> 11 (+18)", out.ID, in.ID, gain, ok)
	}
	if _, _, _, ok := bestCashUpgrade(squad, pool, 0); ok {
		t.Error("no money left: want no upgrade")
	}
}

// The upgrade respects the three-per-club limit.
func TestBestCashUpgradeKeepsClubLimit(t *testing.T) {
	squad := []Candidate{
		{ID: 1, Position: 3, PriceTenths: 50, Club: 1, Value: 10},
		{ID: 2, Position: 2, PriceTenths: 50, Club: 9, Value: 10},
		{ID: 3, Position: 2, PriceTenths: 50, Club: 9, Value: 10},
		{ID: 4, Position: 2, PriceTenths: 50, Club: 9, Value: 10},
	}
	pool := append(append([]Candidate{}, squad...), Candidate{ID: 20, Position: 3, PriceTenths: 60, Club: 9, Value: 30})
	if _, in, _, ok := bestCashUpgrade(squad, pool, 50); ok {
		t.Errorf("upgrade to %d would make four from club 9", in.ID)
	}
}

// End to end: each option reports budget_left_m, and the free-transfer
// option with spare cash names a follow-up.
func TestOptimalTransfersReportsIdleCash(t *testing.T) {
	e := hubEngine(t)
	got, err := e.OptimalTransfers(context.Background(), syntheticTeamID, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	res, ok := got.(*OptimalTransfersResult)
	if !ok {
		t.Fatalf("got %T", got)
	}
	for _, opt := range res.Options {
		want := Round(res.BudgetM-opt.TotalCostM, 1)
		if math.Abs(opt.BudgetLeftM-want) > 0.05 {
			t.Errorf("budget_left_m = %v, want %v", opt.BudgetLeftM, want)
		}
		if opt.BudgetLeftM >= 2 && opt.FollowUpUpgrade != nil && !strings.Contains(opt.IdleCashNote, opt.FollowUpUpgrade.In.Name) {
			t.Errorf("idle_cash_note %q should name the follow-up %s", opt.IdleCashNote, opt.FollowUpUpgrade.In.Name)
		}
	}
}

// A bench goalkeeper upgrade is worth only the bench share of the gain,
// since the first-choice keeper still starts.
func TestBestCashUpgradeScoresOnTheSquadObjective(t *testing.T) {
	squad := []Candidate{
		{ID: 1, Position: 1, PriceTenths: 50, Club: 1, Value: 25}, // first-choice GK
		{ID: 2, Position: 1, PriceTenths: 40, Club: 2, Value: 0},  // bench GK
	}
	pool := append(append([]Candidate{}, squad...),
		Candidate{ID: 3, Position: 1, PriceTenths: 45, Club: 3, Value: 20}, // would still sit behind ID 1
	)
	_, _, gain, ok := bestCashUpgrade(squad, pool, 10)
	if !ok || math.Abs(gain-20*benchWeight) > 1e-9 {
		t.Errorf("gain = %v (ok %v), want %v: the bench share only", gain, ok, 20*benchWeight)
	}
}
