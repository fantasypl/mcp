package algo

import (
	"fmt"

	"github.com/fantasypl/mcp/internal/fpl"
)

// couldNotFetch is the message for a failed fetch of a team's data. It blames
// the team ID only when FPL said it does not know the team; an outage, a rate
// limit or a timeout has nothing to do with the ID.
func couldNotFetch(what string, teamID int, err error) string {
	base := fmt.Sprintf("Could not fetch %s for team %d.", what, teamID)
	kind, status := fpl.ClassifyFailure(err)
	switch kind {
	case fpl.FailureNotFound:
		return base + " Check the team ID is correct."
	case fpl.FailureServer:
		return fmt.Sprintf("%s FPL answered with HTTP %d, which points to FPL being busy or down rather than a wrong team ID. Try again in a minute.", base, status)
	case fpl.FailureTimeout:
		return base + " The request to FPL timed out, which is common around deadlines and does not mean the team ID is wrong. Try again in a minute."
	case fpl.FailureCanceled:
		return base + " The request was cancelled before FPL answered."
	}
	return base + " Try again in a moment. If it keeps failing, check that the team ID is correct."
}
