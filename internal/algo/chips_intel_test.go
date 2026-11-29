package algo

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/fantasypl/mcp/internal/fpl"
)

func scenarioTeamsAndFixtures(t *testing.T) (map[int]*fpl.Team, []fpl.Fixture, *fpl.Bootstrap) {
	t.Helper()
	b := loadJSON[*fpl.Bootstrap](t, testdataPath("chips_scenario", "bootstrap.json"))
	f := loadJSON[[]fpl.Fixture](t, testdataPath("chips_scenario", "fixtures.json"))
	return teamsByID(b), f, b
}

// Tool bug 4: community intel listed clubs that are not in the 2026-27
// Premier League, called a gameweek with 18 of 20 clubs "confirmed", and
// kept gameweeks with no team at all.
func TestValidateCommunityIntel(t *testing.T) {
	teams, fixtures, _ := scenarioTeamsAndFixtures(t)
	all := []string{"ARS", "AVL", "BHA", "BOU", "BRE", "CHE", "COV", "CRY", "EVE", "FUL", "HUL", "IPS", "LEE", "LIV", "MCI", "MUN", "NEW", "NFO"}
	ci := &CommunityIntel{
		DGWs: map[string]SourcedMention{
			"33": {Teams: []string{"ARS", "WHU", "SOU"}, Status: "confirmed", Sources: []string{"premierleague.com"}},
			"26": {Teams: []string{}, Status: "predicted"},
			"1":  {Teams: []string{"ARS"}, Status: "predicted"}, // already played
		},
		BGWs: map[string]SourcedMention{
			"34": {Teams: all, Status: "confirmed"},
			"31": {Teams: []string{"WOL"}, Status: "predicted"},
		},
	}
	got, notes := validateCommunityIntel(ci, teams, fixtures, 2)

	dgw33, ok := got.DGWs["33"]
	if !ok {
		t.Fatalf("GW33 DGW dropped; want it kept with ARS only. notes=%v", notes)
	}
	if strings.Join(dgw33.Teams, ",") != "ARS" {
		t.Errorf("GW33 teams = %v, want [ARS] (WHU and SOU are not in this season's league)", dgw33.Teams)
	}
	// The fixture list has Arsenal playing once in GW33, so "confirmed"
	// is the source's word, not the schedule's.
	if dgw33.Status != "predicted" || dgw33.SourceStatus != "confirmed" {
		t.Errorf("GW33 status = %q (source %q), want predicted (source confirmed)", dgw33.Status, dgw33.SourceStatus)
	}
	for _, gw := range []string{"26", "1"} {
		if _, ok := got.DGWs[gw]; ok {
			t.Errorf("DGW %s kept; want it dropped", gw)
		}
	}
	for _, gw := range []string{"34", "31"} {
		if _, ok := got.BGWs[gw]; ok {
			t.Errorf("BGW %s kept; want it dropped", gw)
		}
	}
	joined := strings.Join(notes, " | ")
	for _, want := range []string{"WHU", "SOU", "WOL", "GW34"} {
		if !strings.Contains(joined, want) {
			t.Errorf("notes %q should mention %s", joined, want)
		}
	}
}

// A mention the fixture list agrees with stays confirmed.
func TestValidateCommunityIntelKeepsScheduledConfirmation(t *testing.T) {
	teams, fixtures, _ := scenarioTeamsAndFixtures(t)
	// Find a team and a gameweek where it really plays twice.
	for i := range fixtures {
		if ev, ok := fixtures[i].EventOf(); ok && ev == 34 {
			fixtures[i].Event = ptr(33)
			break
		}
	}
	counts := teamFixtureCounts(fixtures, 33)
	var doubler string
	for id, c := range counts {
		if c >= 2 {
			doubler = teams[id].ShortName
			break
		}
	}
	ci := &CommunityIntel{DGWs: map[string]SourcedMention{"33": {Teams: []string{doubler}, Status: "confirmed"}}}
	got, _ := validateCommunityIntel(ci, teams, fixtures, 2)
	if got.DGWs["33"].Status != "confirmed" {
		t.Errorf("status = %q, want confirmed: the fixture list has %s twice in GW33", got.DGWs["33"].Status, doubler)
	}
}

// A page for another season is skipped, not parsed.
func TestFetchSkipsOtherSeasonSources(t *testing.T) {
	f := NewDGWIntelFetcher()
	f.now = func() time.Time { return time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC) }
	f.sources = []intelSource{{Name: "stale", URL: "https://example.invalid/2026/01/upcoming-fpl-double-blank-gameweeks-25-26-fpl-season/"}}
	got, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Errors) != 1 || !strings.Contains(got.Errors[0], "2025-26") {
		t.Errorf("errors = %v, want one saying the page is for 2025-26", got.Errors)
	}
}

// Tool bug 5: season_outlook was empty while community intel named a
// GW33 double and a GW34 blank beyond the scan window.
func TestSeasonOutlookIncludesCommunityIntel(t *testing.T) {
	e := newChipsEngine(t)
	e.IntelFetcher = &stubIntelFetcher{intel: &CommunityIntel{
		DGWs: map[string]SourcedMention{"33": {Teams: []string{"ARS", "LIV"}, Status: "confirmed", Sources: []string{"premierleague.com"}}},
		BGWs: map[string]SourcedMention{"34": {Teams: []string{"ARS", "LIV"}, Status: "confirmed", Sources: []string{"premierleague.com"}}},
	}}
	got, err := e.ChipStrategy(context.Background(), 999001)
	if err != nil {
		t.Fatal(err)
	}
	var found33, found34 bool
	for _, g := range got.(*ChipStrategyResult).SeasonOutlook {
		if g.Gameweek == 33 && g.Source == "community" && g.PredictedDGWTeams == 2 {
			found33 = true
		}
		if g.Gameweek == 34 && g.Source == "community" && g.PredictedBlankTeams == 2 {
			found34 = true
		}
	}
	if !found33 || !found34 {
		t.Errorf("season_outlook = %+v, want community rows for GW33 (2 doubling) and GW34 (2 blanking)",
			got.(*ChipStrategyResult).SeasonOutlook)
	}
}
