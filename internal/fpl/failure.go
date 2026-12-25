package fpl

import (
	"context"
	"errors"
	"net"
)

// FailureKind says what kind of failure an FPL call ended in, so a message to
// the user can name the real cause instead of always blaming the team ID.
type FailureKind int

const (
	// FailureUnknown is any error that is not one of the kinds below.
	FailureUnknown FailureKind = iota
	// FailureNotFound is HTTP 404: FPL does not know the team or resource, so
	// a wrong ID is a fair suspect.
	FailureNotFound
	// FailureServer is any other HTTP error status (5xx, 429, 403, ...), which
	// says nothing about whether an ID is right.
	FailureServer
	// FailureTimeout is a deadline or network timeout.
	FailureTimeout
	// FailureCanceled is a cancelled request.
	FailureCanceled
)

// ClassifyFailure returns the kind of failure err is and, for FailureNotFound
// and FailureServer, the HTTP status.
func ClassifyFailure(err error) (FailureKind, int) {
	var he *HTTPError
	var ne net.Error
	switch {
	case errors.As(err, &he) && he.StatusCode == 404:
		return FailureNotFound, he.StatusCode
	case errors.As(err, &he):
		return FailureServer, he.StatusCode
	case errors.Is(err, context.Canceled):
		return FailureCanceled, 0
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return FailureTimeout, 0
	}
	return FailureUnknown, 0
}
