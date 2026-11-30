package algo

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Tool request 17: plan transfers across gameweeks, so "roll or use?" and
// what to do with freed cash have an answer.
func TestOptimalTransferPlans(t *testing.T) {
	e := hubEngine(t)
	start := time.Now()
	got, err := e.OptimalTransferPlans(context.Background(), syntheticTeamID, nil, 2, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("2-gameweek plan took %v", time.Since(start))
	res := got.(*OptimalTransfersResult)
	if res.PlanHorizon != 2 || len(res.Plans) == 0 || res.PlansBasis == "" || res.PlansNote == "" {
		t.Fatalf("plan fields missing: horizon %d, %d plans, basis %q, note %q", res.PlanHorizon, len(res.Plans), res.PlansBasis, res.PlansNote)
	}

	ft := 0
	if res.Plans[0].Steps[0].FreeTransfers > 0 {
		ft = res.Plans[0].Steps[0].FreeTransfers
	}
	var keep *TransferPlan
	for i, p := range res.Plans {
		if p.Rank != i+1 {
			t.Errorf("plan %d has rank %d", i, p.Rank)
		}
		if i > 0 && p.NetProjectedPoints > res.Plans[i-1].NetProjectedPoints {
			t.Errorf("plans out of order at %d", i)
		}
		if len(p.Steps) != 2 {
			t.Fatalf("plan %q has %d steps, want 2", p.Label, len(p.Steps))
		}
		s0, s1 := p.Steps[0], p.Steps[1]
		if s0.FreeTransfers != ft {
			t.Errorf("plan %q starts with %d free transfers, want %d", p.Label, s0.FreeTransfers, ft)
		}
		// FPL's rule: unused free transfers roll, one is added, five at most.
		if want := min(5, max(0, ft-s0.NumTransfers)+1); s1.FreeTransfers != want {
			t.Errorf("plan %q: GW%d has %d free transfers after %d used, want %d", p.Label, s1.Gameweek, s1.FreeTransfers, s0.NumTransfers, want)
		}
		if p.HitCost != 0 {
			t.Errorf("plan %q takes a hit without allow_hits", p.Label)
		}
		for _, s := range p.Steps {
			if s.BankAfterM < -1e-9 {
				t.Errorf("plan %q overspends in GW%d: bank %v", p.Label, s.Gameweek, s.BankAfterM)
			}
			if len(s.TransfersIn) != s.NumTransfers || len(s.TransfersOut) != s.NumTransfers {
				t.Errorf("plan %q GW%d: %d in, %d out, num_transfers %d", p.Label, s.Gameweek, len(s.TransfersIn), len(s.TransfersOut), s.NumTransfers)
			}
		}
		if s0.NumTransfers == 0 && s1.NumTransfers == 0 {
			keep = &res.Plans[i]
		}
	}
	if keep == nil {
		t.Fatal("no plan that keeps the squad, so gain_over_keeping has no baseline")
	}
	if keep.GainOverKeeping != 0 || res.Plans[0].GainOverKeeping < 0 {
		t.Errorf("gain over keeping: keep %v, best %v; want 0 and >= 0", keep.GainOverKeeping, res.Plans[0].GainOverKeeping)
	}
	var sawRollThenUse bool
	for _, p := range res.Plans {
		if p.Steps[0].NumTransfers == 0 && p.Steps[1].NumTransfers > ft {
			sawRollThenUse = true
			if !strings.HasPrefix(p.Label, "Roll GW") {
				t.Errorf("label %q, want it to start with Roll", p.Label)
			}
		}
	}
	if ft < 5 && !sawRollThenUse {
		t.Error("no plan rolls the free transfer and uses both next week")
	}
}

// plan_horizon 1 is plain optimal_transfers.
func TestOptimalTransferPlansHorizonOne(t *testing.T) {
	e := hubEngine(t)
	got, err := e.OptimalTransferPlans(context.Background(), syntheticTeamID, nil, 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if res := got.(*OptimalTransfersResult); res.Plans != nil || res.PlanHorizon != 0 {
		t.Errorf("horizon 1 should add no plans, got %d", len(res.Plans))
	}
}

func TestPlanChoices(t *testing.T) {
	pc := &planContext{}
	if got := pc.choices(2, false); len(got) != 3 || got[0] != 0 || got[2] != 2 {
		t.Errorf("choices(2, not last) = %v, want [0 1 2]", got)
	}
	if got := pc.choices(2, true); len(got) != 1 || got[0] != 2 {
		t.Errorf("choices(2, last) = %v, want [2]", got)
	}
	pc.hits = true
	if got := pc.choices(1, true); len(got) != 2 || got[1] != 2 {
		t.Errorf("choices(1, last, hits) = %v, want [1 2]", got)
	}
}
