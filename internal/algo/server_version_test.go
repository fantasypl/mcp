package algo

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// Issue #81: results say which server build produced them, so a stale
// install can be spotted without comparing field names to the changelog.
func TestMyTeamReportsServerVersion(t *testing.T) {
	e := newEngineWithSquadAndHistory(t, "midseason")
	e.Version = "v9.9.9"
	e.MyTeamSource = &fakeMyTeam{entry: syntheticTeamID, team: squad1MyTeam(t, e)}

	got, err := e.MyTeam(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	res, ok := got.(*MyTeamResult)
	if !ok {
		t.Fatalf("got %T, want *MyTeamResult", got)
	}
	if res.ServerVersion != "v9.9.9" {
		t.Errorf("server_version = %q, want v9.9.9", res.ServerVersion)
	}
}

func TestManagerHubReportsServerVersion(t *testing.T) {
	e := hubEngine(t)
	e.Version = "v9.9.9"
	got, err := e.ManagerHub(context.Background(), syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"server_version":"v9.9.9"`) {
		t.Errorf("hub JSON has no server_version: %.200s", b)
	}
}

// With no version set, the field is left out, so library use and the golden
// files are unchanged.
func TestServerVersionOmittedWhenUnset(t *testing.T) {
	e := hubEngine(t)
	got, err := e.ManagerHub(context.Background(), syntheticTeamID, 5)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "server_version") {
		t.Errorf("server_version present with no version set")
	}
}
