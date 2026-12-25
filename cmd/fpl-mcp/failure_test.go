package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/fantasypl/mcp/internal/fpl"
)

func TestDescribeFailureOnlyBlamesTheIDWhenFPLDoesNotKnowIt(t *testing.T) {
	msg := "Failed to get history for team 42." + idHints[0]
	cases := map[string]struct {
		err         error
		wantKeeps   bool // message returned unchanged
		wantContain string
	}{
		"not found":    {&fpl.HTTPError{StatusCode: 404, URL: "x"}, true, "team ID is correct"},
		"bad request":  {&fpl.HTTPError{StatusCode: 400, URL: "x"}, false, "HTTP 400"},
		"server error": {&fpl.HTTPError{StatusCode: 503, URL: "x"}, false, "HTTP 503"},
		"wrapped 502":  {fmt.Errorf("history: %w", &fpl.HTTPError{StatusCode: 502, URL: "x"}), false, "HTTP 502"},
		"rate limited": {&fpl.HTTPError{StatusCode: 429, URL: "x"}, false, "HTTP 429"},
		"timeout":      {context.DeadlineExceeded, false, "timed out"},
		"cancelled":    {context.Canceled, false, "cancelled"},
		"unknown":      {errors.New("boom"), false, "Try again in a moment"},
	}
	for name, tc := range cases {
		got := describeFailure(msg, tc.err)
		if tc.wantKeeps && got != msg {
			t.Errorf("%s: got %q, want the message unchanged", name, got)
		}
		for _, hint := range idHints {
			if !tc.wantKeeps && strings.HasSuffix(got, hint) {
				t.Errorf("%s: still blames an ID: %q", name, got)
			}
		}
		if !strings.Contains(got, tc.wantContain) {
			t.Errorf("%s: got %q, want it to contain %q", name, got, tc.wantContain)
		}
		if !strings.HasPrefix(got, "Failed to get history for team 42.") {
			t.Errorf("%s: lost the original message: %q", name, got)
		}
	}
}

func TestDescribeFailureHandlesTheLeagueWording(t *testing.T) {
	msg := "Failed to analyze rivals." + idHints[1]
	got := describeFailure(msg, &fpl.HTTPError{StatusCode: 503, URL: "x"})
	if strings.HasSuffix(got, idHints[1]) || !strings.Contains(got, "HTTP 503") {
		t.Errorf("got %q", got)
	}
}

func TestDescribeFailureLeavesOtherMessagesAlone(t *testing.T) {
	const msg = "Failed to get captain picks."
	if got := describeFailure(msg, &fpl.HTTPError{StatusCode: 500, URL: "x"}); got != msg {
		t.Errorf("got %q, want %q", got, msg)
	}
}

// describeFailure only rewrites the exact hints in idHints. If a message in
// main.go drifts to different wording, the rewrite would silently stop, so
// every "Check that the ..." message must end in a known hint.
func TestEveryIDHintInMainIsKnown(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	found := regexp.MustCompile(` Check that the [^"]*"`).FindAllString(string(src), -1)
	if len(found) == 0 {
		t.Fatal("no 'Check that the' messages found in main.go; the scan is stale")
	}
	for _, f := range found {
		msg := strings.TrimSuffix(f, `"`)
		known := false
		for _, hint := range idHints {
			known = known || msg == hint
		}
		if !known {
			t.Errorf("main.go has an ID hint describeFailure does not know: %q", msg)
		}
	}
}
