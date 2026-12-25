package algo

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

func TestCouldNotFetchOnlyBlamesTheTeamIDWhenFPLDoesNotKnowIt(t *testing.T) {
	cases := []struct {
		name        string
		err         error
		wantContain string
		blamesID    bool
	}{
		{"not found", &fpl.HTTPError{StatusCode: 404, URL: "x"}, "Check the team ID is correct.", true},
		{"server error", &fpl.HTTPError{StatusCode: 503, URL: "x"}, "HTTP 503", false},
		{"rate limited", fmt.Errorf("get: %w", &fpl.HTTPError{StatusCode: 429, URL: "x"}), "HTTP 429", false},
		{"bad request", &fpl.HTTPError{StatusCode: 400, URL: "x"}, "HTTP 400", false},
		{"timeout", context.DeadlineExceeded, "timed out", false},
		{"cancelled", context.Canceled, "cancelled", false},
		{"unknown", errors.New("boom"), "Try again in a moment", false},
	}
	for _, tc := range cases {
		got := couldNotFetch("picks", 42, tc.err)
		if !strings.HasPrefix(got, "Could not fetch picks for team 42.") || !strings.Contains(got, tc.wantContain) {
			t.Errorf("%s: got %q, want the prefix and %q", tc.name, got, tc.wantContain)
		}
		if blames := strings.Contains(got, "Check the team ID is correct."); blames != tc.blamesID {
			t.Errorf("%s: blames the team ID = %v, want %v: %q", tc.name, blames, tc.blamesID, got)
		}
	}
}

// failingHistory makes the history fetch fail with err.
type failingHistory struct {
	Client
	err error
}

func (f failingHistory) TeamHistory(context.Context, int) (*fpl.TeamHistory, error) {
	return nil, f.err
}

// An outage in a tool that swallows the error into its result must not tell
// the user their team ID is wrong (issue #80, manager_history).
func TestManagerHistoryDoesNotBlameTheTeamIDForAnOutage(t *testing.T) {
	e := newEngineWithSquadAndHistory(t, "midseason")
	e.client = failingHistory{Client: e.client, err: &fpl.HTTPError{StatusCode: 503, URL: "x"}}

	got, err := e.ManagerHistory(context.Background(), syntheticTeamID)
	if err != nil {
		t.Fatal(err)
	}
	res, ok := got.(*ManagerHistoryError)
	if !ok {
		t.Fatalf("got %T, want *ManagerHistoryError", got)
	}
	if strings.Contains(res.Error, "team ID is correct") || !strings.Contains(res.Error, "HTTP 503") {
		t.Errorf("error = %q, want an outage message that does not blame the team ID", res.Error)
	}
}
