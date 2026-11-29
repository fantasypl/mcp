package algo

import (
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

// A squad of one club's three players plus a fourth from another club,
// against differentials found across the whole game.
func diffFlagFixture() ([]Differential, []*fpl.Player, map[int]*fpl.Player, map[int]*fpl.Team) {
	teams := map[int]*fpl.Team{
		1: {ID: 1, Name: "Newcastle", ShortName: "NEW"},
		2: {ID: 2, Name: "Brentford", ShortName: "BRE"},
	}
	players := []*fpl.Player{
		{ID: 10, WebName: "Owned1", Team: 1},
		{ID: 11, WebName: "Owned2", Team: 1},
		{ID: 12, WebName: "Vuskovic", Team: 1}, // owned, and a differential
		{ID: 20, WebName: "Other", Team: 2},
		{ID: 13, WebName: "ThirdNew", Team: 1}, // not owned, club full
		{ID: 21, WebName: "Legal", Team: 2},
	}
	byID := map[int]*fpl.Player{}
	for _, p := range players {
		byID[p.ID] = p
	}
	squad := []*fpl.Player{byID[10], byID[11], byID[12], byID[20]}
	diffs := []Differential{
		{Rank: 1, Score: 28.3, Player: DifferentialBrief{ID: 12, Name: "Vuskovic"}},
		{Rank: 2, Score: 26.0, Player: DifferentialBrief{ID: 13, Name: "ThirdNew"}},
		{Rank: 3, Score: 24.7, Player: DifferentialBrief{ID: 21, Name: "Legal"}},
	}
	return diffs, squad, byID, teams
}

// Tool bug 2: the hub recommended a differential the manager already owns.
func TestFlagDifferentialsDropsOwnedPlayers(t *testing.T) {
	diffs, squad, byID, teams := diffFlagFixture()
	out := flagDifferentialClubLimits(diffs, squad, byID, teams)
	for _, d := range out {
		if d.Player.ID == 12 {
			t.Fatalf("owned player Vuskovic is still a differential target: %+v", d)
		}
	}
	if len(out) != 2 {
		t.Fatalf("got %d targets, want 2", len(out))
	}
}

// Tool bug 3: after a club-limit demotion, rank 1 had a lower score than
// rank 8 with nothing saying why. A demoted target keeps its score order in
// score_rank and says it was demoted.
func TestFlagDifferentialsExplainsDemotion(t *testing.T) {
	diffs, squad, byID, teams := diffFlagFixture()
	out := flagDifferentialClubLimits(diffs, squad, byID, teams)

	first, second := out[0], out[1]
	if first.Player.ID != 21 || first.Rank != 1 || first.DemotedForClubLimit {
		t.Errorf("first = %+v, want the legal player at rank 1, not demoted", first)
	}
	if second.Player.ID != 13 || second.Rank != 2 || !second.DemotedForClubLimit {
		t.Errorf("second = %+v, want ThirdNew at rank 2, demoted", second)
	}
	if second.ScoreRank != 1 || first.ScoreRank != 2 {
		t.Errorf("score ranks = %d, %d; want 2 for the legal player and 1 for the demoted one",
			first.ScoreRank, second.ScoreRank)
	}
	if second.ClubLimitNote == "" {
		t.Error("demoted target needs a club_limit_note")
	}
}
