package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/fantasypl/mcp/internal/fpl"
)

// teamIDHint ends most tool failure messages. It is only fair when FPL said
// the team does not exist; an outage or a timeout has nothing to do with the
// team ID, and blaming it sends people hunting for a mistake they did not make.
const teamIDHint = " Check that the team ID is correct and try again."

// describeFailure rewrites a failure message so it names the real cause.
// Messages without the team ID hint are returned unchanged.
func describeFailure(message string, err error) string {
	base, ok := strings.CutSuffix(message, teamIDHint)
	if !ok {
		return message
	}
	var he *fpl.HTTPError
	var ne net.Error
	switch {
	case errors.As(err, &he) && (he.StatusCode == http.StatusNotFound || he.StatusCode == http.StatusBadRequest):
		return message // FPL does not know this team or request: the ID is a fair suspect
	case errors.As(err, &he):
		return fmt.Sprintf("%s FPL answered with HTTP %d, which points to FPL being busy or down rather than a wrong team ID. Try again in a minute.", base, he.StatusCode)
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return base + " The request to FPL timed out, which is common around deadlines and does not mean the team ID is wrong. Try again in a minute."
	default:
		return base + " Try again in a moment. If it keeps failing, check that the team ID is correct."
	}
}
