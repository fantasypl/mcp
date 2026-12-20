package fpl

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestClassifyFailure(t *testing.T) {
	cases := []struct {
		name     string
		err      error
		want     FailureKind
		wantCode int
	}{
		{"not found", &HTTPError{StatusCode: 404, URL: "x"}, FailureNotFound, 404},
		{"wrapped not found", fmt.Errorf("history: %w", &HTTPError{StatusCode: 404}), FailureNotFound, 404},
		{"bad request is not blamed on the ID", &HTTPError{StatusCode: 400}, FailureServer, 400},
		{"server error", &HTTPError{StatusCode: 503}, FailureServer, 503},
		{"rate limited", &HTTPError{StatusCode: 429}, FailureServer, 429},
		{"forbidden", &HTTPError{StatusCode: 403}, FailureServer, 403},
		{"deadline", context.DeadlineExceeded, FailureTimeout, 0},
		{"wrapped deadline", fmt.Errorf("get: %w", context.DeadlineExceeded), FailureTimeout, 0},
		{"cancelled", context.Canceled, FailureCanceled, 0},
		{"unknown", errors.New("boom"), FailureUnknown, 0},
		{"nil", nil, FailureUnknown, 0},
	}
	for _, tc := range cases {
		got, code := ClassifyFailure(tc.err)
		if got != tc.want || code != tc.wantCode {
			t.Errorf("%s: got (%v, %d), want (%v, %d)", tc.name, got, code, tc.want, tc.wantCode)
		}
	}
}
