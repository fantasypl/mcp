package algo

import (
	"context"
	"strings"
	"testing"
)

// Tool bug 11: transfer_suggestions' fixture.opponent was a raw team ID.
// It is now the short name, with the ID in opponent_id.
func TestTransferSuggestionOpponentIsAName(t *testing.T) {
	e := hubEngine(t)
	out, err := e.TransferSuggestionsIncluding(context.Background(), syntheticTeamID, 1, 2.0, allSquadIDs(t, e))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := e.client.Bootstrap(context.Background())
	teams := teamsByID(b)
	res := out.(*TransferSuggestionsResult)
	checked := 0
	for _, s := range res.TransferSuggestions {
		for _, in := range s.TransferInOptions {
			if in.Fixture == nil {
				continue
			}
			checked++
			if want := shortName(teams[in.Fixture.OpponentID]); in.Fixture.Opponent != want || want == "" {
				t.Fatalf("fixture %+v: opponent %q, want %q for opponent_id %d", in.Fixture, in.Fixture.Opponent, want, in.Fixture.OpponentID)
			}
			if in.Fixture.FDRRaw < 1 || in.Fixture.FDRRaw > 5 {
				t.Fatalf("fixture %+v: fdr_raw out of 1-5", in.Fixture)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no transfer option had a fixture")
	}
	if !strings.Contains(res.FDRBasis, "fdr_raw") {
		t.Errorf("fdr_basis = %q, want it to explain fdr_raw", res.FDRBasis)
	}
}

// Tool bug 10: the hub and fixture_outlook showed a blended FDR (1.4-2.6)
// while pick_xi showed FPL's raw 1-5, so one fixture read 1.8 in one tool
// and 3 in another. Every output now carries both, and says which is which.
func TestFDRRawAndBlendedEverywhere(t *testing.T) {
	ctx := context.Background()
	e := hubEngine(t)

	hub, err := e.ManagerHub(ctx, syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	if hub.FDRBasis == "" {
		t.Error("hub has no fdr_basis")
	}
	for _, s := range hub.Squad {
		if s.FDR != nil && (s.FDRRaw == nil || *s.FDRRaw < 1 || *s.FDRRaw > 5) {
			t.Errorf("hub squad %s: fdr %v but fdr_raw %v", s.Name, *s.FDR, s.FDRRaw)
		}
	}

	outlook, err := e.FixtureOutlook(ctx, 3, "")
	if err != nil {
		t.Fatal(err)
	}
	if outlook.FDRBasis == "" {
		t.Error("fixture_outlook has no fdr_basis")
	}
	for _, team := range outlook.TeamsByDifficulty {
		for _, f := range team.Fixtures {
			if f.FDRRaw < 1 || f.FDRRaw > 5 {
				t.Fatalf("outlook fixture %+v: fdr_raw out of 1-5", f)
			}
		}
	}

	px, err := e.PickXI(ctx, syntheticTeamID, nil)
	if err != nil {
		t.Fatal(err)
	}
	res := px.(*PickXIResult)
	if res.FDRBasis == "" {
		t.Error("pick_xi has no fdr_basis")
	}
	for _, p := range res.StartingXI {
		if p.Components.FDR > 0 && p.Components.FDRBlended == 0 {
			t.Errorf("pick_xi %s: fdr %d but no fdr_blended", p.Name, p.Components.FDR)
		}
	}
}
