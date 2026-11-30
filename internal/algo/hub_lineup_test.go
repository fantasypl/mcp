package algo

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// Tool bug 14: the hub only reordered the bench, so a misselected XI that
// pick_xi catches went unflagged. The hub now carries pick_xi's own
// suggestion, from the same scoring code.
func TestHubSuggestedLineupMatchesPickXI(t *testing.T) {
	ctx := context.Background()
	e := hubEngine(t)
	hub, err := e.ManagerHub(ctx, syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	px, err := e.PickXI(ctx, syntheticTeamID, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := px.(*PickXIResult)
	got := hub.SuggestedLineup
	if got == nil {
		t.Fatal("hub has no suggested_lineup")
	}
	if got.Formation != want.Formation {
		t.Errorf("formation %s, want pick_xi's %s", got.Formation, want.Formation)
	}
	var gotIDs, wantIDs []int
	for _, p := range got.StartingXI {
		gotIDs = append(gotIDs, p.ElementID)
	}
	for _, p := range want.StartingXI {
		wantIDs = append(wantIDs, p.ID)
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("XI %v, want pick_xi's %v", gotIDs, wantIDs)
	}
	if !slices.Equal(got.ChangesFromYourXI.In, want.ChangesFromYourXI.In) {
		t.Errorf("changes in %v, want %v", got.ChangesFromYourXI.In, want.ChangesFromYourXI.In)
	}
}

// Benching the best starter is flagged as a misselection.
func TestHubFlagsMisselection(t *testing.T) {
	ctx := context.Background()
	e := hubEngine(t)
	stub := e.client.(*StubClient)
	picks := stub.picks[picksKey{syntheticTeamID, 1}]
	b, _ := stub.Bootstrap(ctx)
	byID := map[int]int{}
	for i := range b.Elements {
		byID[b.Elements[i].ID] = i
	}
	// The outfield starter with the highest points per game, and the bench
	// outfielder of the same position.
	star := -1
	for i, pk := range picks.Picks {
		p := &b.Elements[byID[pk.Element]]
		if pk.Position > 11 || p.ElementType == 1 {
			continue
		}
		if star == -1 || p.PointsPerGame.Float() > b.Elements[byID[picks.Picks[star].Element]].PointsPerGame.Float() {
			star = i
		}
	}
	starPlayer := &b.Elements[byID[picks.Picks[star].Element]]
	bench := -1
	for i, pk := range picks.Picks {
		if pk.Position > 11 && b.Elements[byID[pk.Element]].ElementType == starPlayer.ElementType {
			bench = i
			break
		}
	}
	if bench == -1 {
		t.Skip("no same-position bench player to swap with")
	}
	picks.Picks[star].Element, picks.Picks[bench].Element = picks.Picks[bench].Element, picks.Picks[star].Element

	hub, err := e.ManagerHub(ctx, syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	l := hub.SuggestedLineup
	if !slices.Contains(l.ChangesFromYourXI.In, starPlayer.WebName) {
		t.Errorf("changes in %v, want %s brought back into the XI", l.ChangesFromYourXI.In, starPlayer.WebName)
	}
	if l.PickScoreGain <= misselectionThreshold || l.MisselectionWarning == "" || !strings.Contains(l.MisselectionWarning, starPlayer.WebName) {
		t.Errorf("gain %v, warning %q; want a warning naming %s", l.PickScoreGain, l.MisselectionWarning, starPlayer.WebName)
	}
}

// The suggested bench order no longer carries the deprecated ep_next.
func TestHubBenchOrderHasNoEPNext(t *testing.T) {
	e := hubEngine(t)
	hub, err := e.ManagerHub(context.Background(), syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(hub.SuggestedBenchOrder)
	if strings.Contains(string(b), "ep_next") {
		t.Errorf("suggested_bench_order still has ep_next: %s", b)
	}
}
