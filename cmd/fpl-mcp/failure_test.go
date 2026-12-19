package main

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

func TestDescribeFailureOnlyBlamesTheTeamIDWhenFPLDoesNotKnowIt(t *testing.T) {
	msg := "Failed to get history for team 42." + teamIDHint
	cases := map[string]struct {
		err         error
		wantKeeps   bool // message returned unchanged
		wantContain string
	}{
		"not found":    {&fpl.HTTPError{StatusCode: 404, URL: "x"}, true, "team ID is correct"},
		"server error": {&fpl.HTTPError{StatusCode: 503, URL: "x"}, false, "HTTP 503"},
		"wrapped 502":  {fmt.Errorf("history: %w", &fpl.HTTPError{StatusCode: 502, URL: "x"}), false, "HTTP 502"},
		"rate limited": {&fpl.HTTPError{StatusCode: 429, URL: "x"}, false, "HTTP 429"},
		"timeout":      {context.DeadlineExceeded, false, "timed out"},
		"unknown":      {errors.New("boom"), false, "Try again in a moment"},
	}
	for name, tc := range cases {
		got := describeFailure(msg, tc.err)
		if tc.wantKeeps && got != msg {
			t.Errorf("%s: got %q, want the message unchanged", name, got)
		}
		if !tc.wantKeeps && strings.HasSuffix(got, teamIDHint) {
			t.Errorf("%s: still blames the team ID: %q", name, got)
		}
		if !strings.Contains(got, tc.wantContain) {
			t.Errorf("%s: got %q, want it to contain %q", name, got, tc.wantContain)
		}
		if !strings.HasPrefix(got, "Failed to get history for team 42.") {
			t.Errorf("%s: lost the original message: %q", name, got)
		}
	}
}

func TestDescribeFailureLeavesOtherMessagesAlone(t *testing.T) {
	const msg = "Failed to get captain picks."
	if got := describeFailure(msg, &fpl.HTTPError{StatusCode: 500, URL: "x"}); got != msg {
		t.Errorf("got %q, want %q", got, msg)
	}
}
