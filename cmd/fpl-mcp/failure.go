package main

import (
	"fmt"
	"strings"

	"github.com/fantasypl/mcp/internal/fpl"
)

// idHints end tool failure messages. Each is only fair when FPL said the team
// (or league) does not exist; an outage or a timeout has nothing to do with
// the ID, and blaming it sends people hunting for a mistake they did not make.
var idHints = []string{
	" Check that the team ID is correct and try again.",
	" Check that the league ID and team ID are correct and try again.",
	" Check that the league ID is correct and try again.",
}

// describeFailure rewrites a failure message so it names the real cause.
// Messages without an ID hint are returned unchanged.
func describeFailure(message string, err error) string {
	var base string
	for _, hint := range idHints {
		if b, ok := strings.CutSuffix(message, hint); ok {
			base = b
			break
		}
	}
	if base == "" {
		return message
	}
	kind, status := fpl.ClassifyFailure(err)
	switch kind {
	case fpl.FailureNotFound:
		return message // FPL does not know this team: the ID is a fair suspect
	case fpl.FailureServer:
		return fmt.Sprintf("%s FPL answered with HTTP %d, which points to FPL being busy or down rather than a wrong ID. Try again in a minute.", base, status)
	case fpl.FailureTimeout:
		return base + " The request to FPL timed out, which is common around deadlines and does not mean an ID is wrong. Try again in a minute."
	case fpl.FailureCanceled:
		return base + " The request was cancelled before FPL answered."
	}
	return base + " Try again in a moment. If it keeps failing, check that the IDs are correct."
}
