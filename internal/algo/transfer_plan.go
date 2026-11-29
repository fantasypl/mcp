package algo

import (
	"context"
	"fmt"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// Multi-gameweek transfer planning (tool request 17).
//
// optimal_transfers on its own answers "what is the best move this
// gameweek?". The real question is often "should I use my free transfer
// now, or roll it and make two next week?", and what to do with money a
// sale frees up. Both need more than one gameweek of decisions.
//
// A plan is a sequence of transfer counts, one per planned gameweek. Free
// transfers follow FPL's rule: unused ones roll over, one is added each
// gameweek, and at most five can be held:
//
//	FT(next) = min(5, max(0, FT - used) + 1)
//
// Each step re-solves the squad with Solve, locked to the squad the step
// before left, so money freed in one step is spent in the next. A step's
// objective is the projection over the rest of the 5-gameweek window, so
// a step does not buy for one week only.
//
// Plans are compared on one basis: over the same 5 gameweeks, each
// gameweek's best XI (plus the bench at benchWeight) from the squad in
// force that gameweek, minus hits. A rolled transfer therefore costs the
// points the unmade move would have earned in the meantime, and earns
// whatever the larger later move gains.
//
// Pruning keeps the tree small. Solve's MaxChanges is an upper bound, so
// at the last planned step using every free transfer dominates using fewer
// (rolling has no value inside the window), and only earlier steps branch.
// Steps that reach the same squad with the same free transfers are solved
// once.

// MaxPlanHorizon is the most gameweeks plan_horizon can plan.
const MaxPlanHorizon = 3

// planSolveTimeLimit caps each step's search. A plan runs several searches
// in sequence, so each gets less time than a single optimal_transfers
// search; a capped step is reported as optimal: false.
const planSolveTimeLimit = 4 * time.Second

// maxHeldFreeTransfers is FPL's cap on rolled free transfers.
const maxHeldFreeTransfers = 5

// TransferPlan is one sequence of transfers across the planned gameweeks.
type TransferPlan struct {
	Rank int `json:"rank"`
	// Label describes the plan in words, e.g. "Roll GW12, then 2
	// transfers in GW13".
	Label string     `json:"label"`
	Steps []PlanStep `json:"steps"`
	// ProjectedPoints is the plan's score before hits, on PlansBasis.
	ProjectedPoints    float64 `json:"projected_points"`
	HitCost            int     `json:"hit_cost"`
	NetProjectedPoints float64 `json:"net_projected_points"`
	// GainOverKeeping is NetProjectedPoints minus the plan that makes no
	// transfers at all.
	GainOverKeeping float64 `json:"gain_over_keeping"`
	// Optimal is false when any step's search hit its time limit.
	Optimal bool `json:"optimal"`
}

// PlanStep is one gameweek of a plan.
type PlanStep struct {
	Gameweek int `json:"gameweek"`
	// FreeTransfers is how many free transfers the step starts with.
	FreeTransfers int                `json:"free_transfers"`
	NumTransfers  int                `json:"num_transfers"`
	HitCost       int                `json:"hit_cost"`
	TransfersOut  []OptimalSquadSlot `json:"transfers_out"`
	TransfersIn   []OptimalSquadSlot `json:"transfers_in"`
	// BankAfterM is the money left once the step's transfers are made.
	BankAfterM float64 `json:"bank_after_m"`
}

// plansBasis states how plans are scored.
func plansBasis(startGW int) string {
	return fmt.Sprintf(
		"Each plan is scored over gameweeks %d-%d: for each gameweek, the best starting XI from the squad in force that week at full value plus the bench at %g, using next-gameweek projections (as pick_xi), minus hits. "+
			"Free transfers roll as in FPL (unused ones carry over, one is added each gameweek, at most five are held), and money a sale frees is spent by later steps. "+
			"This is a different basis from options' projected_points (one 5-gameweek projection per player), so compare plans with plans.",
		startGW, startGW+xpHorizonGWs-1, benchWeight)
}

// planNode is one squad state in the plan tree.
type planNode struct {
	step       int // 0-based planned step this node's transfers were made in; -1 for the root
	squad      []Candidate
	ft         int // free transfers available at the next step
	hits       int // total hit cost so far (negative)
	optimal    bool
	parent     *planNode
	numChanges int
	stepHit    int
}

// planContext is what every step of the tree shares.
type planContext struct {
	tc       *transferContext
	horizon  int
	hits     bool
	original map[int]SquadPrice // selling prices of the original squad
	// gwValues[g][id] is a player's projection for gameweek g alone.
	gwValues map[int]map[int]float64
	// stepCandidates[s] are candidates valued over the rest of the window
	// from planned step s, at market price.
	stepCandidates [][]Candidate
}

// OptimalTransferPlans plans transfers across horizon gameweeks (2 or
// more), on top of optimal_transfers' single-gameweek options. With
// allowHits, each step may also take one hit.
func (e *Engine) OptimalTransferPlans(ctx context.Context, teamID int, gameweek *int, horizon int, allowHits bool) (any, error) {
	single, err := e.OptimalTransfers(ctx, teamID, gameweek, allowHits)
	if err != nil {
		return nil, err
	}
	res, ok := single.(*OptimalTransfersResult)
	if !ok || horizon < 2 {
		return single, nil
	}
	horizon = min(horizon, MaxPlanHorizon)

	tc, terr, err := e.loadTransferContext(ctx, teamID, gameweek)
	if err != nil {
		return nil, err
	}
	if terr != nil {
		return terr, nil
	}
	plans, partial, err := planTransfers(ctx, tc, horizon, allowHits)
	if err != nil {
		return nil, err
	}
	res.PlanHorizon = horizon
	res.Plans = plans
	res.PlansBasis = plansBasis(tc.gw)
	res.PlansNote = plansVerdict(plans, tc.gw)
	if partial {
		res.Partial = true
		res.PartialNote = partialNoteText
	}
	return res, nil
}

// planTransfers builds and scores the plan tree.
func planTransfers(ctx context.Context, tc *transferContext, horizon int, allowHits bool) ([]TransferPlan, bool, error) {
	pc := &planContext{tc: tc, horizon: horizon, hits: allowHits, original: tc.selling, gwValues: map[int]map[int]float64{}}

	// Per-gameweek values for scoring, over the whole 5-gameweek window.
	for g := tc.gw; g < tc.gw+xpHorizonGWs; g++ {
		w := buildProjectionWindow(tc.fixtures, g, 1)
		vals := make(map[int]float64, len(tc.bootstrap.Elements))
		for i := range tc.bootstrap.Elements {
			p := &tc.bootstrap.Elements[i]
			vals[p.ID] = projectExpectedPoints(p, w[p.Team])
		}
		pc.gwValues[g] = vals
	}
	// Candidates valued over the rest of the window from each step.
	everyone := make(map[int]bool, len(tc.lockedIDs))
	for _, id := range tc.lockedIDs {
		everyone[id] = true
	}
	for s := 0; s < horizon; s++ {
		w := buildProjectionWindow(tc.fixtures, tc.gw+s, xpHorizonGWs-s)
		pc.stepCandidates = append(pc.stepCandidates, buildCandidates(tc.bootstrap.Elements, w, nil, everyone))
	}

	root := &planNode{step: -1, ft: tc.mgr.FreeTransfers, optimal: true}
	for _, id := range tc.lockedIDs {
		if p := tc.byID[id]; p != nil {
			root.squad = append(root.squad, Candidate{ID: id, Position: p.ElementType, Club: p.Team, PriceTenths: pc.priceOf(id)})
		}
	}

	leaves, err := pc.expand(ctx, []*planNode{root})
	if err != nil {
		return nil, false, err
	}

	partial := false
	plans := make([]TransferPlan, 0, len(leaves))
	for _, leaf := range leaves {
		plan := pc.planOf(leaf)
		partial = partial || !plan.Optimal
		plans = append(plans, plan)
	}
	slices.SortStableFunc(plans, func(a, b TransferPlan) int {
		switch {
		case a.NetProjectedPoints > b.NetProjectedPoints:
			return -1
		case a.NetProjectedPoints < b.NetProjectedPoints:
			return 1
		}
		return transfersIn(a) - transfersIn(b) // fewer moves first on a tie
	})
	keep := 0.0
	for _, p := range plans {
		if transfersIn(p) == 0 {
			keep = p.NetProjectedPoints
		}
	}
	for i := range plans {
		plans[i].Rank = i + 1
		plans[i].GainOverKeeping = Round(plans[i].NetProjectedPoints-keep, 2)
	}
	return plans, partial, nil
}

func transfersIn(p TransferPlan) int {
	n := 0
	for _, s := range p.Steps {
		n += s.NumTransfers
	}
	return n
}

// priceOf is what a player is worth in this plan: his selling price while he
// is still one of the original squad, his market price otherwise (a
// player bought during the plan sells for what he cost, prices held
// fixed).
func (pc *planContext) priceOf(id int) int {
	if sp, ok := pc.original[id]; ok {
		return sp.SellingTenths
	}
	if p := pc.tc.byID[id]; p != nil {
		return p.NowCost
	}
	return 0
}

// expand solves every child of every node, one planned step at a time,
// and returns the leaves.
func (pc *planContext) expand(ctx context.Context, level []*planNode) ([]*planNode, error) {
	for step := 0; step < pc.horizon; step++ {
		type job struct {
			parent *planNode
			k      int
		}
		var jobs []job
		last := step == pc.horizon-1
		for _, n := range level {
			ks := pc.choices(n.ft, last)
			// The plan that never transfers is the baseline every other
			// plan's gain_over_keeping is measured against, so it is kept
			// even though "use them all" dominates it at the last step.
			if last && !slices.Contains(ks, 0) && madeNoChanges(n) {
				ks = append([]int{0}, ks...)
			}
			for _, k := range ks {
				jobs = append(jobs, job{n, k})
			}
		}
		children := make([]*planNode, len(jobs))
		g, gctx := errgroup.WithContext(ctx)
		g.SetLimit(max(1, runtime.NumCPU()))
		for i, j := range jobs {
			g.Go(func() error {
				if gctx.Err() != nil {
					return gctx.Err()
				}
				child, err := pc.solveStep(j.parent, step, j.k)
				children[i] = child
				return err
			})
		}
		if err := g.Wait(); err != nil {
			return nil, err
		}
		level = dedupeNodes(children)
	}
	return level, nil
}

// choices lists the transfer ceilings to try at a step with ft free
// transfers. At the last step only "use them all" is tried, since Solve's
// ceiling is an upper bound and rolling has no value inside the window.
// With hits allowed, one paid transfer more is also tried.
func (pc *planContext) choices(ft int, last bool) []int {
	var out []int
	if last {
		out = []int{ft}
	} else {
		for k := 0; k <= ft; k++ {
			out = append(out, k)
		}
	}
	if pc.hits {
		out = append(out, ft+1)
	}
	return out
}

// solveStep makes at most k transfers from parent's squad.
func (pc *planContext) solveStep(parent *planNode, step, k int) (*planNode, error) {
	child := &planNode{step: step, parent: parent, optimal: parent.optimal}
	if k == 0 {
		child.squad = parent.squad
		child.ft = min(maxHeldFreeTransfers, parent.ft+1)
		child.hits = parent.hits
		return child, nil
	}

	locked := make([]int, len(parent.squad))
	lockedSet := make(map[int]bool, len(parent.squad))
	for i, c := range parent.squad {
		locked[i] = c.ID
		lockedSet[c.ID] = true
	}
	cands := pc.candidatesFor(step, parent.squad)
	r, err := Solve(cands, SquadConstraints{
		BudgetTenths:  pc.tc.budgetTenths,
		PositionQuota: fplQuota,
		MaxPerClub:    3,
		Locked:        locked,
		MaxChanges:    k,
		TimeLimit:     planSolveTimeLimit,
		Lineup:        &fplLineup,
	})
	if err != nil {
		return nil, err
	}
	child.squad = r.Squad
	child.optimal = parent.optimal && r.Optimal
	changes := 0
	for _, c := range r.Squad {
		if !lockedSet[c.ID] {
			changes++
		}
	}
	child.numChanges = changes
	paid := max(0, changes-parent.ft)
	child.stepHit = hitCost * paid
	child.hits = parent.hits + child.stepHit
	child.ft = min(maxHeldFreeTransfers, max(0, parent.ft-changes)+1)
	return child, nil
}

// candidatesFor values every candidate over the rest of the window from
// this step, priced for a squad that is currently squad: owned original
// players at their selling price, everyone else at market price.
func (pc *planContext) candidatesFor(step int, squad []Candidate) []Candidate {
	base := pc.stepCandidates[step]
	have := make(map[int]bool, len(base))
	out := make([]Candidate, 0, len(base)+len(squad))
	owned := make(map[int]bool, len(squad))
	for _, c := range squad {
		owned[c.ID] = true
	}
	for _, c := range base {
		c.PriceTenths = pc.tc.byID[c.ID].NowCost
		if owned[c.ID] {
			c.PriceTenths = pc.priceOf(c.ID)
		}
		out = append(out, c)
		have[c.ID] = true
	}
	// A squad player outside this step's pool must still be representable.
	for _, c := range squad {
		if have[c.ID] {
			continue
		}
		p := pc.tc.byID[c.ID]
		w := buildProjectionWindow(pc.tc.fixtures, pc.tc.gw+step, xpHorizonGWs-step)
		out = append(out, Candidate{ID: c.ID, Position: p.ElementType, Club: p.Team, PriceTenths: pc.priceOf(c.ID), Value: projectExpectedPoints(p, w[p.Team])})
	}
	return out
}

// dedupeNodes drops nodes that repeat another's squad, free transfers and
// hits: they lead to the same plans.
func dedupeNodes(nodes []*planNode) []*planNode {
	seen := make(map[string]bool, len(nodes))
	out := nodes[:0]
	for _, n := range nodes {
		ids := make([]int, len(n.squad))
		for i, c := range n.squad {
			ids[i] = c.ID
		}
		sort.Ints(ids)
		var b strings.Builder
		for _, id := range ids {
			b.WriteString(strconv.Itoa(id))
			b.WriteByte(',')
		}
		key := fmt.Sprintf("%s|%d|%d|%s", b.String(), n.ft, n.hits, pathKey(n))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, n)
	}
	return out
}

// madeNoChanges is true for the root and for nodes whose whole path rolled.
func madeNoChanges(n *planNode) bool {
	for x := n; x != nil; x = x.parent {
		if x.numChanges > 0 {
			return false
		}
	}
	return true
}

// pathKey distinguishes when the changes were made, since that changes the
// score even when the final squad is the same.
func pathKey(n *planNode) string {
	var parts []string
	for x := n; x != nil && x.step >= 0; x = x.parent {
		parts = append(parts, strconv.Itoa(x.numChanges))
	}
	return strings.Join(parts, "-")
}

// planOf scores a leaf and lays out its steps.
func (pc *planContext) planOf(leaf *planNode) TransferPlan {
	var chain []*planNode
	for n := leaf; n != nil; n = n.parent {
		chain = append([]*planNode{n}, chain...)
	}
	// chain[0] is the root; chain[s+1] is the squad after planned step s.
	squadAt := func(g int) []Candidate {
		s := min(g-pc.tc.gw, pc.horizon-1)
		return chain[s+1].squad
	}

	total := 0.0
	for g := pc.tc.gw; g < pc.tc.gw+xpHorizonGWs; g++ {
		vals := pc.gwValues[g]
		sq := squadAt(g)
		scored := make([]Candidate, len(sq))
		for i, c := range sq {
			c.Value = vals[c.ID]
			scored[i] = c
		}
		total += fplSquadValue(scored)
	}

	plan := TransferPlan{Optimal: leaf.optimal, HitCost: leaf.hits}
	var labels []string
	for s := 0; s < pc.horizon; s++ {
		prev, cur := chain[s], chain[s+1]
		inPrev := make(map[int]bool, len(prev.squad))
		for _, c := range prev.squad {
			inPrev[c.ID] = true
		}
		inCur := make(map[int]bool, len(cur.squad))
		for _, c := range cur.squad {
			inCur[c.ID] = true
		}
		step := PlanStep{Gameweek: pc.tc.gw + s, FreeTransfers: prev.ft, NumTransfers: cur.numChanges, HitCost: cur.stepHit,
			TransfersOut: []OptimalSquadSlot{}, TransfersIn: []OptimalSquadSlot{}}
		spent := 0
		for _, c := range cur.squad {
			spent += c.PriceTenths
			if !inPrev[c.ID] {
				step.TransfersIn = append(step.TransfersIn, slotOf(pc.tc.byID[c.ID], pc.tc.teams, c.PriceTenths, pc.gwValues[pc.tc.gw+s][c.ID]))
			}
		}
		for _, c := range prev.squad {
			if !inCur[c.ID] {
				step.TransfersOut = append(step.TransfersOut, slotOf(pc.tc.byID[c.ID], pc.tc.teams, c.PriceTenths, pc.gwValues[pc.tc.gw+s][c.ID]))
			}
		}
		step.BankAfterM = float64(pc.tc.budgetTenths-spent) / 10
		plan.Steps = append(plan.Steps, step)

		switch {
		case step.NumTransfers == 0:
			labels = append(labels, fmt.Sprintf("roll GW%d", step.Gameweek))
		case step.NumTransfers == 1:
			labels = append(labels, fmt.Sprintf("1 transfer in GW%d", step.Gameweek))
		default:
			labels = append(labels, fmt.Sprintf("%d transfers in GW%d", step.NumTransfers, step.Gameweek))
		}
	}
	if plan.HitCost != 0 {
		labels = append(labels, fmt.Sprintf("hits %d", plan.HitCost))
	}
	label := strings.Join(labels, ", then ")
	plan.Label = strings.ToUpper(label[:1]) + label[1:]
	plan.ProjectedPoints = Round(total, 2)
	plan.NetProjectedPoints = Round(total+float64(plan.HitCost), 2)
	return plan
}

// plansVerdict answers "roll or use?" from the ranked plans.
func plansVerdict(plans []TransferPlan, gw int) string {
	if len(plans) == 0 {
		return ""
	}
	bestUse, bestRoll := -1, -1
	for i, p := range plans {
		if p.Steps[0].NumTransfers == 0 {
			if bestRoll == -1 {
				bestRoll = i
			}
		} else if bestUse == -1 {
			bestUse = i
		}
	}
	top := plans[0]
	switch {
	case bestUse == -1 || bestRoll == -1:
		return fmt.Sprintf("Best plan: %s (net %s).", top.Label, FloatStr(top.NetProjectedPoints))
	case bestRoll == 0:
		return fmt.Sprintf("Rolling in GW%d comes out ahead: the best plan (%s) projects %s more than the best plan that moves now (%s). The difference is small when under about 2 points.",
			gw, top.Label, FloatStr(Round(top.NetProjectedPoints-plans[bestUse].NetProjectedPoints, 2)), plans[bestUse].Label)
	default:
		return fmt.Sprintf("Moving in GW%d comes out ahead: the best plan (%s) projects %s more than the best plan that rolls (%s). The difference is small when under about 2 points.",
			gw, top.Label, FloatStr(Round(top.NetProjectedPoints-plans[bestRoll].NetProjectedPoints, 2)), plans[bestRoll].Label)
	}
}
