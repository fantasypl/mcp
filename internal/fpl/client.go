package fpl

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// The TTLs are behavioural, not incidental — live scores go stale in seconds
// while bootstrap-static is ~1.3 MB and changes slowly, so each endpoint's
// TTL is tuned to its own staleness rather than sharing one blanket value.
const (
	DefaultBaseURL = "https://fantasy.premierleague.com/api"

	DefaultTTL = 300 * time.Second // bootstrap, fixtures, element-summary
	LiveTTL    = 30 * time.Second  // event/{gw}/live
	EntryTTL   = 60 * time.Second  // entry picks, history, event-status
	NoCache    = time.Duration(-1) // explicit bypass; distinct from a zero value

	maxRetries     = 2
	retryDelay     = time.Second
	requestTimeout = 10 * time.Second

	// sharedFetchTimeout bounds one shared (singleflight) fetch, retries
	// included: three attempts at requestTimeout plus the 1s and 2s backoff.
	sharedFetchTimeout = (maxRetries+1)*requestTimeout + 3*retryDelay

	// The FPL API rejects requests without a browser-shaped User-Agent.
	userAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
		"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0.0.0 Safari/537.36"
)

type entry struct {
	val     any
	expires time.Time
}

// Client fetches from the FPL API with a TTL cache.
//
// Two concurrency properties are deliberate:
//
//   - The cache is mutex-guarded, so concurrent requests cannot race while
//     reading or updating it.
//   - Concurrent misses for the same URL collapse via singleflight, so a cold
//     start with several algorithms in flight triggers one bootstrap fetch
//     rather than one per caller.
type Client struct {
	BaseURL string
	HTTP    *http.Client

	// Auth is the optional FPL login. Nil, the default, means only public
	// endpoints are used and every logged-in call returns
	// fplauth.ErrNotConfigured.
	Auth TokenSource

	mu    sync.RWMutex
	cache map[string]entry
	sf    singleflight.Group

	// Injected for deterministic tests.
	now   func() time.Time
	sleep func(context.Context, time.Duration) error
}

// NewClient returns a Client with the package defaults.
func NewClient() *Client {
	return &Client{
		BaseURL: DefaultBaseURL,
		HTTP:    &http.Client{Timeout: requestTimeout},
		cache:   make(map[string]entry),
		now:     time.Now,
		sleep:   sleepCtx,
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// ClearCache drops every cached entry.
func (c *Client) ClearCache() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache = make(map[string]entry)
}

func (c *Client) lookup(url string) (any, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	e, ok := c.cache[url]
	if !ok || c.now().After(e.expires) {
		return nil, false
	}
	return e.val, true
}

func (c *Client) store(url string, v any, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cache[url] = entry{val: v, expires: c.now().Add(ttl)}
}

// HTTPError is a non-2xx response. It is retried like a transport error.
type HTTPError struct {
	StatusCode int
	URL        string
}

func (e *HTTPError) Error() string {
	return fmt.Sprintf("fpl: %s returned %d", e.URL, e.StatusCode)
}

// fetch retrieves and decodes path into T, honouring the cache.
//
// It is a package-level function rather than a method because Go methods
// cannot carry their own type parameters.
func fetch[T any](ctx context.Context, c *Client, path string, ttl time.Duration) (T, error) {
	return fetchWith[T](ctx, c, path, ttl, nil)
}

// fetchWith is fetch with extra request headers, such as a login token.
func fetchWith[T any](ctx context.Context, c *Client, path string, ttl time.Duration, hdr http.Header) (T, error) {
	var zero T
	url := c.BaseURL + path

	if ttl > 0 {
		if v, ok := c.lookup(url); ok {
			if typed, ok := v.(T); ok {
				return typed, nil
			}
			// A type mismatch means two endpoints share a URL with different
			// shapes, which would be a bug here rather than bad input.
			return zero, fmt.Errorf("fpl: cached value for %s has unexpected type %T", url, v)
		}
	}

	// Collapse concurrent misses. The shared result is the decoded value, so
	// waiters neither refetch nor re-decode.
	//
	// The shared fetch must not run on the first caller's context. Several
	// tools run at once (fpl_manager_hub alongside manager_history, say),
	// and the hub cancels its errgroup context as soon as it returns. If the
	// fetch used that context, every other tool waiting on the same URL
	// would fail with context.Canceled. So the fetch runs detached from any
	// one caller's cancellation, bounded by its own timeout, and each caller
	// waits on its own context instead.
	ch := c.sf.DoChan(url, func() (any, error) {
		// Another goroutine may have populated the cache while we queued.
		if ttl > 0 {
			if v, ok := c.lookup(url); ok {
				return v, nil
			}
		}
		fetchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), sharedFetchTimeout)
		defer cancel()
		out, err := do[T](fetchCtx, c, url, hdr)
		if err != nil {
			return nil, err
		}
		if ttl > 0 {
			c.store(url, out, ttl)
		}
		return out, nil
	})
	var v any
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return zero, res.Err
		}
		v = res.Val
	}
	typed, ok := v.(T)
	if !ok {
		return zero, fmt.Errorf("fpl: %s decoded to unexpected type %T", url, v)
	}
	return typed, nil
}

// do performs the request with the retry policy: up to 3 attempts with
// a linear 1s, 2s backoff. Transport errors, 5xx, 408 and 429 are retried;
// other 4xx responses and malformed JSON fail at once.
func do[T any](ctx context.Context, c *Client, url string, hdr http.Header) (T, error) {
	var zero T
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		out, err := attemptOnce[T](ctx, c, url, hdr)
		if err == nil {
			return out, nil
		}
		lastErr = err

		// A malformed body will not fix itself, and a cancelled context must
		// not be retried.
		if ctx.Err() != nil {
			return zero, ctx.Err()
		}
		var de *json.SyntaxError
		if ok := asJSONError(err, &de); ok {
			return zero, err
		}
		// A client error such as 404 is an answer, not a transient fault.
		// optimal_transfers and transfer_suggestions ask for next
		// gameweek's picks first and expect a 404 before the deadline, so
		// retrying it cost about 3.8s on every call.
		if he, ok := err.(*HTTPError); ok && !retryableStatus(he.StatusCode) {
			return zero, err
		}

		if attempt < maxRetries {
			if err := c.sleep(ctx, retryDelay*time.Duration(attempt+1)); err != nil {
				return zero, err
			}
		}
	}
	return zero, fmt.Errorf("fpl: %s failed after %d attempts: %w", url, maxRetries+1, lastErr)
}

func attemptOnce[T any](ctx context.Context, c *Client, url string, hdr http.Header) (T, error) {
	var zero T

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return zero, err
	}
	req.Header.Set("User-Agent", userAgent)
	for k, v := range hdr {
		req.Header[k] = v
	}

	hc := c.HTTP
	if len(hdr) > 0 {
		// Go forwards custom headers across a redirect, so a login token
		// would follow one to any host. Logged-in requests never redirect.
		cp := *c.HTTP
		cp.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		hc = &cp
	}
	resp, err := hc.Do(req)
	if err != nil {
		return zero, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		return zero, &HTTPError{StatusCode: resp.StatusCode, URL: url}
	}

	var out T
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return zero, fmt.Errorf("fpl: decode %s: %w", url, err)
	}
	return out, nil
}

// retryableStatus reports whether a non-2xx status may succeed on retry:
// any 5xx, plus 408 Request Timeout and 429 Too Many Requests.
func retryableStatus(code int) bool {
	return code >= 500 || code == http.StatusRequestTimeout || code == http.StatusTooManyRequests
}

func asJSONError(err error, target **json.SyntaxError) bool {
	for err != nil {
		if e, ok := err.(*json.SyntaxError); ok {
			*target = e
			return true
		}
		u, ok := err.(interface{ Unwrap() error })
		if !ok {
			return false
		}
		err = u.Unwrap()
	}
	return false
}

// ---------------------------------------------------------------------------
// Endpoint wrappers, one per FPL API path.
// ---------------------------------------------------------------------------

// Bootstrap returns GET /bootstrap-static/ — every player, team, gameweek and
// scoring rule. ~1.3 MB, so it is cached aggressively.
func (c *Client) Bootstrap(ctx context.Context) (*Bootstrap, error) {
	return fetch[*Bootstrap](ctx, c, "/bootstrap-static/", DefaultTTL)
}

// Fixtures returns GET /fixtures/ — all 380 fixtures with FDR ratings.
func (c *Client) Fixtures(ctx context.Context) ([]Fixture, error) {
	return fetch[[]Fixture](ctx, c, "/fixtures/", DefaultTTL)
}

// LivePoints returns GET /event/{gw}/live/ — real-time points during matches.
func (c *Client) LivePoints(ctx context.Context, gw int) (*LiveResponse, error) {
	return fetch[*LiveResponse](ctx, c, fmt.Sprintf("/event/%d/live/", gw), LiveTTL)
}

// PlayerSummary returns GET /element-summary/{id}/ — per-player history and
// upcoming fixtures.
func (c *Client) PlayerSummary(ctx context.Context, playerID int) (*PlayerSummary, error) {
	return fetch[*PlayerSummary](ctx, c, fmt.Sprintf("/element-summary/%d/", playerID), DefaultTTL)
}

// TeamPicks returns GET /entry/{team}/event/{gw}/picks/ — a manager's squad
// for that gameweek. See TeamPicks' doc comment for why this, unlike every
// other endpoint here, cannot be sourced from anywhere but a live season.
func (c *Client) TeamPicks(ctx context.Context, teamID, gw int) (*TeamPicks, error) {
	return fetch[*TeamPicks](ctx, c, fmt.Sprintf("/entry/%d/event/%d/picks/", teamID, gw), EntryTTL)
}

// TeamHistory returns GET /entry/{team}/history/.
func (c *Client) TeamHistory(ctx context.Context, teamID int) (*TeamHistory, error) {
	return fetch[*TeamHistory](ctx, c, fmt.Sprintf("/entry/%d/history/", teamID), DefaultTTL)
}

// LeagueTTL is shorter than most endpoint TTLs since a live league table
// shifts as gameweeks progress, but long enough that repeated calls within a
// session do not hammer the API.
const LeagueTTL = 120 * time.Second

// LeagueStandings returns GET /leagues-classic/{league_id}/standings/.
func (c *Client) LeagueStandings(ctx context.Context, leagueID int) (*LeagueStandings, error) {
	return fetch[*LeagueStandings](ctx, c, fmt.Sprintf("/leagues-classic/%d/standings/", leagueID), LeagueTTL)
}

// ManagerTransfers returns GET /entry/{team_id}/transfers/ — every transfer a
// manager has made this season, most recent first.
func (c *Client) ManagerTransfers(ctx context.Context, teamID int) ([]ManagerTransfer, error) {
	return fetch[[]ManagerTransfer](ctx, c, fmt.Sprintf("/entry/%d/transfers/", teamID), LeagueTTL)
}

// EventStatus returns GET /event-status/ — whether bonus points are confirmed.
func (c *Client) EventStatus(ctx context.Context) (*EventStatusResponse, error) {
	return fetch[*EventStatusResponse](ctx, c, "/event-status/", EntryTTL)
}

// ManagerStatus is a manager's auto-detected status for the current
// gameweek, derived from their picks and season history rather than fetched
// directly: bank, free transfers, chips used and remaining, and rank.
type ManagerStatus struct {
	Bank                float64    `json:"bank"`
	FreeTransfers       int        `json:"free_transfers"`
	OverallRank         int        `json:"overall_rank"`
	TotalPoints         int        `json:"total_points"`
	CurrentGameweek     int        `json:"current_gameweek"`
	NextGameweek        int        `json:"next_gameweek"`
	ChipsUsed           []ChipUsed `json:"chips_used"`
	ChipsRemaining      []string   `json:"chips_remaining"`
	ChipActiveThisGW    *string    `json:"chip_active_this_gw"`
	TransfersMadeThisGW int        `json:"transfers_made_this_gw"`
	PointsOnBenchThisGW int        `json:"points_on_bench_this_gw"`
}

// ChipUsed is one chip play, as reported in ManagerStatus.ChipsUsed.
type ChipUsed struct {
	Name     string `json:"name"`
	Gameweek int    `json:"gameweek"`
}

// allChips are the four chips available each half-season. FPL resets the
// full set after gameweek 19, so a chip played in gameweek 5 is available
// again in gameweek 20.
var allChips = []string{"3xc", "bboost", "freehit", "wildcard"}

const chipHalfwayGW = 19

// ManagerStatus fetches a manager's current-gameweek picks and season
// history and derives bank, free transfers, and remaining chips from them.
func (c *Client) ManagerStatus(ctx context.Context, teamID int, b *Bootstrap) (*ManagerStatus, error) {
	currentGW := b.CurrentGameweek()

	picks, err := c.TeamPicks(ctx, teamID, currentGW)
	if err != nil {
		return nil, err
	}
	history, err := c.TeamHistory(ctx, teamID)
	if err != nil {
		return nil, err
	}
	return DeriveManagerStatus(picks, history, b), nil
}

// DeriveManagerStatus computes a manager's status from already-fetched
// picks and history — the pure half of ManagerStatus, split out so a stub
// Client backed by canned fixtures can produce the same result without a
// second copy of this logic.
//
// Free transfer logic: a wildcard or free hit active this gameweek resets
// to 1; zero transfers made last gameweek means it rolled over, estimated
// at 2 (the true count needs the prior gameweek's balance, which isn't
// available here); otherwise 1.
func DeriveManagerStatus(picks *TeamPicks, history *TeamHistory, b *Bootstrap) *ManagerStatus {
	currentGW := b.CurrentGameweek()
	eh := picks.EntryHistory
	bank := float64(eh.Bank) / 10

	var chipThisGW *string
	for _, ch := range history.Chips {
		if ch.Event == currentGW {
			name := ch.Name
			chipThisGW = &name
			break
		}
	}

	const maxFreeTransfers = 5
	var freeTransfers int
	switch {
	case chipThisGW != nil && (*chipThisGW == "wildcard" || *chipThisGW == "freehit"):
		freeTransfers = 1
	case eh.EventTransfers == 0:
		freeTransfers = min(maxFreeTransfers, 2)
	default:
		freeTransfers = 1
	}

	usedThisHalf := map[string]bool{}
	for _, ch := range history.Chips {
		if (currentGW > chipHalfwayGW) == (ch.Event > chipHalfwayGW) {
			usedThisHalf[ch.Name] = true
		}
	}
	chipsRemaining := make([]string, 0, len(allChips))
	for _, ch := range allChips {
		if !usedThisHalf[ch] {
			chipsRemaining = append(chipsRemaining, ch)
		}
	}

	chipsUsed := make([]ChipUsed, 0, len(history.Chips))
	for _, ch := range history.Chips {
		chipsUsed = append(chipsUsed, ChipUsed{Name: ch.Name, Gameweek: ch.Event})
	}

	return &ManagerStatus{
		Bank:                math.Round(bank*10) / 10,
		FreeTransfers:       freeTransfers,
		OverallRank:         eh.OverallRank,
		TotalPoints:         eh.TotalPoints,
		CurrentGameweek:     currentGW,
		NextGameweek:        b.NextGameweek(),
		ChipsUsed:           chipsUsed,
		ChipsRemaining:      chipsRemaining,
		ChipActiveThisGW:    chipThisGW,
		TransfersMadeThisGW: eh.EventTransfers,
		PointsOnBenchThisGW: eh.PointsOnBench,
	}
}
