package algo

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
)

// v0.3.0 deprecated FPL's ep_next in tool output (FPL sets it equal to form
// in 2026-27, issue #42) and chip_strategy's confidence_score (a copy of
// chip_score), and promised to remove both in the next release. v0.4.0
// does. This pins that no tool output carries them any more.
var removedKey = regexp.MustCompile(`"(ep_next|ep_this|ep_note|ep_rankings|ep_captain_suggestion|confidence_score)"`)

func assertNoRemovedKeys(t *testing.T, tool string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if m := removedKey.FindAllString(string(b), -1); len(m) > 0 {
		t.Errorf("%s output still has removed keys %v", tool, m)
	}
}

func TestDeprecatedFieldsAreRemoved(t *testing.T) {
	ctx := context.Background()
	e := hubEngine(t)

	hub, err := e.ManagerHub(ctx, syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	assertNoRemovedKeys(t, "fpl_manager_hub", hub)

	cap, err := e.CaptainPicks(ctx, nil, 5)
	if err != nil {
		t.Fatal(err)
	}
	assertNoRemovedKeys(t, "captain_pick", cap)

	cmp, err := newCompareEngine(t, "midseason").ComparePlayers(ctx, []string{"Haaland", "B.Fernandes"}, 4)
	if err != nil {
		t.Fatal(err)
	}
	assertNoRemovedKeys(t, "player_comparison", cmp)

	scout, err := e.SquadScout(ctx, syntheticTeamID)
	if err != nil {
		t.Fatal(err)
	}
	assertNoRemovedKeys(t, "squad_scout", scout)

	chips, err := newChipsEngine(t).ChipStrategy(ctx, 999001)
	if err != nil {
		t.Fatal(err)
	}
	assertNoRemovedKeys(t, "chip_strategy", chips)
}
