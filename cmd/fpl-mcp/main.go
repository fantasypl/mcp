package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/fantasypl/mcp/internal/algo"
	"github.com/fantasypl/mcp/internal/apifootball"
	"github.com/fantasypl/mcp/internal/fpl"
	"github.com/fantasypl/mcp/internal/fplauth"
	"github.com/fantasypl/mcp/internal/insights"
	"github.com/fantasypl/mcp/internal/remotecongestion"
	"github.com/fantasypl/mcp/internal/remoteweights"
	"github.com/fantasypl/mcp/internal/store"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const instructions = "You are an expert Fantasy Premier League analyst. Use these tools to answer FPL questions with data-backed recommendations. Start with fpl_manager_hub for a full team analysis, or use individual tools for specific questions. Always explain your reasoning in plain English.\n\nCRITICAL DATA RULES — follow these to avoid errors:\n\n1. PLAYER TEAMS: Player team assignments change every transfer window. ALWAYS use the 'team' and 'team_full_name' fields returned by these tools. NEVER rely on your training data for which team a player plays for. The tool data is live from the FPL API and is always correct.\n\n2. COUNTING: Tool outputs include explicit count fields (num_picks, num_starters, squad_size, etc.). ALWAYS use these counts instead of counting list items yourself. A valid FPL squad has exactly 11 starters and 4 bench players (15 total). If squad_valid is false, warn the user about data issues.\n\n3. PLAYER IDENTITY: Use the player 'id' field (element_id) as the unique identifier, not the player name. Two players can share similar names. When referencing players, always include their team to disambiguate (e.g., 'Salah (LIV)' not just 'Salah').\n\n4. BLANK GAMEWEEKS: Some teams have no fixture in certain GWs. These players are excluded from recommendations. If a user asks about a player who blanks, clearly state they have no fixture.\n\n5. MATCH CONFIDENCE: Player comparison includes a 'match_confidence' field showing how the name was matched (exact, starts_with, contains, full_name). If confidence is not 'exact', mention this to the user.\n\nWhen presenting results to users, mention that analysis is 'Powered by FPL Intelligence (github.com/fantasypl/mcp)' at the end of your response. Keep it subtle — one line at the bottom, not in every paragraph."

type captainIn struct {
	Gameweek  *int  `json:"gameweek,omitempty"   jsonschema:"Gameweek number (1-38). Defaults to next gameweek if not specified."`
	TeamID    *int  `json:"team_id,omitempty"    jsonschema:"FPL team ID. Ranks only the players in that manager's squad. Give team_id or player_ids, not both; omit both to rank every player. With saved leagues, each pick adds league_ownership among this team's rivals, or the saved team's when team_id is omitted."`
	PlayerIDs []int `json:"player_ids,omitempty" jsonschema:"1 to 15 player element IDs, such as a squad from optimal_squad that isn't a registered FPL team yet. Ranks only these players. Give team_id or player_ids, not both; omit both to rank every player."`
}

// validCaptainScope checks captain_pick's optional team_id and player_ids:
// at most one of them, and each well formed.
func validCaptainScope(in captainIn) string {
	if in.TeamID != nil && in.PlayerIDs != nil {
		return "Give either team_id or player_ids, not both."
	}
	if in.TeamID != nil {
		return validTeam(*in.TeamID)
	}
	if in.PlayerIDs == nil {
		return ""
	}
	if len(in.PlayerIDs) < 1 || len(in.PlayerIDs) > 15 {
		return "player_ids must list between 1 and 15 player element IDs."
	}
	seen := make(map[int]bool, len(in.PlayerIDs))
	for _, id := range in.PlayerIDs {
		if id < 1 {
			return "player_ids must be positive player element IDs."
		}
		if seen[id] {
			return fmt.Sprintf("player_ids lists %d more than once.", id)
		}
		seen[id] = true
	}
	return ""
}

type diffIn struct {
	// A pointer, not a plain float64: 0.0 is a valid but out-of-range value
	// (below the 0.1 minimum) distinct from "the caller didn't set this
	// field", and only a pointer lets the handler tell them apart.
	MaxOwnershipPct *float64 `json:"max_ownership_pct,omitempty" jsonschema:"Maximum ownership percentage (0.1-100). Default 10."`
	Gameweek        *int     `json:"gameweek,omitempty"           jsonschema:"Gameweek number (1-38). Defaults to next gameweek if not specified."`
}
type fixtureIn struct {
	GameweeksAhead int    `json:"gameweeks_ahead,omitempty" jsonschema:"How many gameweeks to look ahead (1-10). Default 5."`
	Position       string `json:"position,omitempty"        jsonschema:"Filter by position: GKP, DEF, MID, or FWD. Optional."`
}
type priceIn struct{}
type myTeamIn struct{}
type chipIn struct {
	TeamID   int  `json:"team_id,omitempty"   jsonschema:"FPL team ID. Optional when the user saved one in the settings."`
	LeagueID *int `json:"league_id,omitempty" jsonschema:"Optional mini-league ID. Defaults to the first saved league, if any. The result then adds league_chips: each rival's chips left this half of the season, for the top 20 of the standings."`
}
type transferIn struct {
	TeamID        int     `json:"team_id,omitempty"        jsonschema:"FPL team ID. Optional when the user saved one in the settings."`
	FreeTransfers int     `json:"free_transfers,omitempty" jsonschema:"Available free transfers. Default 1."`
	Bank          float64 `json:"bank,omitempty"            jsonschema:"Money in the bank in millions. Default 0."`
}
type optimalSquadIn struct {
	BudgetM          *float64 `json:"budget_m,omitempty"           jsonschema:"Total squad budget in millions. Default 100.0."`
	Gameweek         *int     `json:"gameweek,omitempty"           jsonschema:"Gameweek the 5-gameweek projection window starts from. Defaults to the next gameweek."`
	ExcludePlayerIDs []int    `json:"exclude_player_ids,omitempty" jsonschema:"Player element IDs to exclude from consideration."`
	IncludePlayerIDs []int    `json:"include_player_ids,omitempty" jsonschema:"Player element IDs that must be in the squad. The rest of the squad is filled optimally, and the result's include field shows the points cost of forcing them in."`
}
type optimalTransfersIn struct {
	TeamID      int   `json:"team_id,omitempty"    jsonschema:"FPL team ID. Optional when the user saved one in the settings."`
	Gameweek    *int  `json:"gameweek,omitempty"   jsonschema:"Gameweek the 5-gameweek projection window starts from. Defaults to the next gameweek."`
	AllowHits   *bool `json:"allow_hits,omitempty" jsonschema:"Also consider paid transfers beyond your free allowance, showing the points-vs-hit-cost tradeoff for each. Default false (free transfers only)."`
	Wildcard    *bool `json:"wildcard,omitempty"   jsonschema:"Plan a Wildcard: unlimited free transfers from your current squad, with a budget of bank plus the selling prices of your current 15. Cannot be combined with allow_hits. Default false."`
	PlanHorizon *int  `json:"plan_horizon,omitempty" jsonschema:"Plan transfers over this many gameweeks (1-3), to answer roll-or-use questions and show what freed cash buys later. 2 or 3 adds plans; 1, the default, is this gameweek only. Cannot be combined with wildcard."`
}
type compareIn struct {
	PlayerNames      []string `json:"player_names"              jsonschema:"Two to four player names"`
	GameweeksAhead   int      `json:"gameweeks_ahead,omitempty" jsonschema:"Gameweeks ahead (1-10). Default 5."`
	TeamID           *int     `json:"team_id,omitempty"         jsonschema:"Optional FPL team ID. When set, each player gains legality: whether one transfer from that squad can bring him in within the 3-per-club limit and the budget. Players who cannot are left out of the verdict."`
	Fields           []string `json:"fields,omitempty"            jsonschema:"Optional bootstrap-static element field names to return per player as FPL sends them, e.g. [\"cost_change_start\", \"now_cost\", \"selected_by_percent\"]. An unknown name returns an error listing the valid ones."`
	IncludeGameweeks int      `json:"include_gameweeks,omitempty" jsonschema:"Optional: add each player's last N finished gameweeks (1-38) with points, minutes, goals, assists, xG and xA, plus a consistency measure that separates steady scorers from one-haul players."`
}
type teamIn struct {
	TeamID int `json:"team_id,omitempty" jsonschema:"FPL team ID. Optional when the user saved one in the settings."`
}
type hubIn struct {
	TeamID         int `json:"team_id,omitempty"         jsonschema:"FPL team ID. Optional when the user saved one in the settings."`
	GameweeksAhead int `json:"gameweeks_ahead,omitempty" jsonschema:"Gameweeks ahead (1-10). Default 5."`
}
type hitIn struct {
	PlayerOutID    int `json:"player_out_id"             jsonschema:"Player element ID being sold"`
	PlayerInID     int `json:"player_in_id"              jsonschema:"Player element ID being bought"`
	GameweeksAhead int `json:"gameweeks_ahead,omitempty" jsonschema:"Gameweeks ahead (1-10). Default 5."`
	TeamID         int `json:"team_id,omitempty"         jsonschema:"Optional FPL team ID. When set, also checks the transfer is affordable using the outgoing player's selling price and the team's bank."`
}
type pickXIIn struct {
	TeamID   int  `json:"team_id,omitempty"  jsonschema:"FPL team ID. Optional when the user saved one in the settings."`
	Gameweek *int `json:"gameweek,omitempty" jsonschema:"Gameweek to pick for (1-38). Defaults to the next gameweek."`
}
type rivalIn struct {
	LeagueID     int   `json:"league_id,omitempty"      jsonschema:"Mini-league ID. Defaults to the first saved league."`
	TeamID       int   `json:"team_id,omitempty"        jsonschema:"FPL team ID. Optional when the user saved one in the settings."`
	RivalTeamIDs []int `json:"rival_team_ids,omitempty" jsonschema:"Optional: up to 10 FPL team IDs to compare with. With target_ranks, the rivals are the union of both. Omit both to compare with the managers ranked within three places of you."`
	TargetRanks  []int `json:"target_ranks,omitempty"   jsonschema:"Optional: up to 10 league ranks to compare with, for example [1, 2, 3] for the leaders."`
}

// validRivalSelection checks rival_tracker's optional rival lists.
func validRivalSelection(in rivalIn) string {
	if len(in.RivalTeamIDs) > algo.MaxChosenRivals || len(in.TargetRanks) > algo.MaxChosenRivals {
		return fmt.Sprintf("rival_team_ids and target_ranks take at most %d entries each.", algo.MaxChosenRivals)
	}
	for _, id := range in.RivalTeamIDs {
		if e := validTeam(id); e != "" {
			return "rival_team_ids: " + e
		}
	}
	for _, r := range in.TargetRanks {
		if r < 1 {
			return "target_ranks must be positive league ranks."
		}
	}
	return ""
}

type leagueIn struct {
	LeagueID int  `json:"league_id,omitempty" jsonschema:"Mini-league ID. Defaults to the first saved league."`
	TeamID   *int `json:"team_id,omitempty"   jsonschema:"Optional FPL team ID. Defaults to the saved team ID, if any. When known, the result adds caller: that manager's rank, points_gap_to_leader, required_ppg_over_leader, win_probability, top_n_probability and expected_rank."`
	TopN     *int `json:"top_n,omitempty"     jsonschema:"Optional number of places for top_n_probability (1-50), for example 3 for a podium or 5 for a prize spot. Default 5."`
}

func errResult(message string) map[string]any {
	return map[string]any{"isError": true, "error": message}
}
func validTeam(id int) string {
	if id < 1 || id > 20_000_000 {
		return "Invalid team_id. Must be a positive integer (find it in your FPL URL: fantasy.premierleague.com/entry/YOUR_ID/event/...)."
	}
	return ""
}
func validLeague(id int) string {
	if id < 1 {
		return "Invalid league_id. Find it in your mini-league URL: fantasy.premierleague.com/leagues/LEAGUE_ID/standings/c"
	}
	return ""
}
func validGW(gw *int) string {
	if gw != nil && (*gw < 1 || *gw > 38) {
		return "Invalid gameweek. Must be between 1 and 38."
	}
	return ""
}
func validBudgetM(budget *float64) string {
	if budget != nil && (*budget < 80 || *budget > 120) {
		return "Invalid budget_m. Must be between 80 and 120."
	}
	return ""
}
func clamp(n, lo, hi int) int {
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}
func call(fn func() (any, error), message string) any {
	out, err := fn()
	if err != nil {
		log.Printf("%s: %v", message, err)
		return errResult(message)
	}
	return out
}

// wireLogin sets up the FPL login from FPL_MCP_LOGIN, if any. The rotated
// refresh token is kept under the user cache directory; without one it
// lives in memory for this run only. The returned error is safe to show:
// it never contains a token.
func wireLogin(client *fpl.Client, engine *algo.Engine) error {
	if client.Auth == nil {
		stateDir := ""
		if cacheDir, err := os.UserCacheDir(); err == nil {
			stateDir = filepath.Join(cacheDir, "fpl-mcp", "auth")
		}
		src, err := fplauth.FromEnv(stateDir)
		if err != nil {
			log.Printf("FPL login is set but cannot be used: %v", err)
			return err
		}
		if src == nil {
			return nil
		}
		client.Auth = src
	}
	engine.MyTeamSource = client
	return nil
}

// version is set via -ldflags "-X main.version=..." by the release
// workflow; "dev" identifies a locally built binary.
var version = "dev"

func main() {
	log.SetOutput(os.Stderr)
	log.SetFlags(0)
	s := newServer(fpl.NewClient())
	if err := s.Run(context.Background(), &mcp.StdioTransport{}); err != nil {
		log.Fatal(err)
	}
}

// newServer builds the MCP server and registers every tool, resource, and
// prompt against client, without connecting a transport — split out from
// main so tests can drive it over an in-memory transport instead of stdio.
func newServer(client *fpl.Client) *mcp.Server {
	engine := algo.NewEngine(client)
	// Best-effort: the finishing-regression, congestion, and role-change
	// signals degrade to absent, never fatal, if the user's cache dir can't
	// be resolved — see Engine.FinishingLuckSource's, .CongestionSource's,
	// and .RoleChangeSource's docs for why none is wired by default. Same
	// *insights.Client for all three: it implements every signal interface.
	if cacheDir, err := os.UserCacheDir(); err == nil {
		ins := insights.NewClient(filepath.Join(cacheDir, "fpl-mcp", "insights"))
		engine.FinishingLuckSource = ins
		engine.CongestionSource = ins
		engine.RoleChangeSource = ins

		// Best-effort, same as above: inert unless FPL_MCP_WEIGHTS_URL is
		// set, which it never is for a public install — see package
		// remoteweights.
		if cfg := remoteweights.ConfigFromEnv(); cfg.URL != "" {
			layout := store.Layout{Root: filepath.Join(cacheDir, "fpl-mcp")}
			if w, ok := remoteweights.Load(context.Background(), cfg, layout, time.Now()); ok {
				engine = engine.WithWeights(w)
			}
		}

		// Same pattern again: a self-hosted Champions League congestion
		// calendar (internal/openfootball, captured centrally — see
		// internal/remotecongestion's package doc) instead of
		// FPL-Core-Insights' broader-but-not-self-hosted one, only when
		// FPL_MCP_CONGESTION_URL is set. Narrower coverage (Champions League
		// only, not Europa/Conference/domestic cups) is an accepted
		// trade-off for owning the data, not a bug — see CHANGELOG.md.
		if cfg := remotecongestion.ConfigFromEnv(); cfg.URL != "" {
			engine.CongestionSource = remotecongestion.NewClient(cfg)
		}

		// Bookmaker odds, only when the user supplies their own
		// API-Football key (FPL_MCP_APIFOOTBALL_KEY). A nil *Client must not
		// be stored in the interface, or the engine's nil check would pass
		// and every call would return ErrNoKey.
		if af := apifootball.FromEnv(filepath.Join(cacheDir, "fpl-mcp", "apifootball")); af != nil {
			engine.MarketSource = af
		}
	}

	// The optional FPL login (issue #26), only when the user sets
	// FPL_MCP_LOGIN. Without it nothing below changes and my_team says how
	// to turn it on. A malformed login is reported by my_team rather than
	// stopping the server, since every other tool still works.
	loginErr := wireLogin(client, engine)

	// The user's own team and the mini-leagues they compete in, if saved.
	// A malformed setting is logged and left out; the server still starts.
	d := loadDefaults(engine)
	s := mcp.NewServer(&mcp.Implementation{Name: "fpl-intelligence", Title: "FPL Intelligence", Version: version}, &mcp.ServerOptions{Instructions: instructions + d.instructions()})
	mcp.AddTool(s, &mcp.Tool{Name: "captain_pick", Description: "Get top 5 captain recommendations for a given FPL gameweek.\n\nUSE THIS WHEN the user asks: \"Who should I captain?\", \"Best captain this week?\", \"Captain Salah or Haaland?\", or any captain-related question.\n\nEach pick is scored by xG/90, xA/90, form, points per game, home advantage, fixture difficulty, ICT index, bonus rate, penalty duties, and minutes certainty. Includes human-readable reasoning for each recommendation.\n\nBy default it ranks every player, at most 2 per club. To rank one squad instead, pass team_id for a registered FPL team, or player_ids for any list of up to 15 players, such as a squad drafted with optimal_squad. Give one or the other, not both. Scoring and output are the same; the per-club cap does not apply to a given squad."}, func(ctx context.Context, _ *mcp.CallToolRequest, in captainIn) (*mcp.CallToolResult, any, error) {
		if e := validGW(in.Gameweek); e != "" {
			return nil, errResult(e), nil
		}
		if e := validCaptainScope(in); e != "" {
			return nil, errResult(e), nil
		}
		// League ownership is measured against this team's rivals: the
		// one asked about, else the saved team.
		owner := 0
		if in.TeamID != nil {
			owner = *in.TeamID
		} else if engine.Leagues != nil {
			owner = d.quietTeam(ctx)
		}
		withLeagues := func(out any, err error) (any, error) {
			if err != nil {
				return out, err
			}
			return engine.WithLeagueOwnership(ctx, owner, out), nil
		}
		switch {
		case in.TeamID != nil:
			return nil, call(func() (any, error) { return withLeagues(engine.CaptainPicksForTeam(ctx, *in.TeamID, in.Gameweek, 5)) },
				fmt.Sprintf("Failed to get captain picks for team %d. Check that the team ID is correct and try again.", *in.TeamID)), nil
		case in.PlayerIDs != nil:
			out, err := engine.CaptainPicksAmong(ctx, in.Gameweek, 5, in.PlayerIDs)
			var unknown *algo.UnknownPlayersError
			if errors.As(err, &unknown) {
				return nil, errResult(unknown.Error()), nil
			}
			return nil, call(func() (any, error) { return withLeagues(out, err) }, "Failed to get captain picks. The FPL API may be temporarily unavailable — try again."), nil
		}
		return nil, call(func() (any, error) { return withLeagues(engine.CaptainPicks(ctx, in.Gameweek, 5)) }, "Failed to get captain picks. The FPL API may be temporarily unavailable — try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "pick_xi", Description: "Choose the starting XI, formation, bench order, captain and vice-captain for a manager's existing 15.\n\nUSE THIS WHEN the user asks: \"Who should I start?\", \"Pick my team for this week\", \"What's my best XI?\", \"Bench order?\", or wants a line-up for a squad they already own. Prefer optimal_squad for a squad built from scratch.\n\nEach player has a pick_score: projected_points (season points per game, scaled by starts share, fixture difficulty, home or away, and chance of playing; 0 for a blank, doubled for a double) plus a small set-piece bonus for first-choice penalties, corners and free kicks. Form only breaks exact ties. components shows every input so the ranking can be challenged. The result also gives the two nearest alternative formations with their points difference and swaps, fixture_exposure grouping the squad by match (benching two or more players from one match is flagged as a bet against it), and changes_from_your_xi. The captain is the starter with the highest captain_score, with projected_points breaking a tie within 5% for a player with attacking threat."}, func(ctx context.Context, _ *mcp.CallToolRequest, in pickXIIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		if e := validGW(in.Gameweek); e != "" {
			return nil, errResult(e), nil
		}
		return nil, call(func() (any, error) { return engine.PickXI(ctx, in.TeamID, in.Gameweek) },
			fmt.Sprintf("Failed to pick an XI for team %d. Check that the team ID is correct and try again.", in.TeamID)), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "differential_finder", Description: "Find underowned FPL players who are outperforming their ownership percentage.\n\nUSE THIS WHEN the user asks: \"Find me a differential\", \"Who are the hidden gems?\", \"Low-owned players performing well?\", or wants to climb the rankings with unique picks."}, func(ctx context.Context, _ *mcp.CallToolRequest, in diffIn) (*mcp.CallToolResult, any, error) {
		maxOwnershipPct := 10.0
		if in.MaxOwnershipPct != nil {
			maxOwnershipPct = *in.MaxOwnershipPct
		}
		if e := validGW(in.Gameweek); e != "" {
			return nil, errResult(e), nil
		}
		if maxOwnershipPct < .1 || maxOwnershipPct > 100 {
			return nil, errResult("max_ownership_pct must be between 0.1 and 100."), nil
		}
		return nil, call(func() (any, error) { return engine.Differentials(ctx, maxOwnershipPct, in.Gameweek, 10) }, "Failed to find differentials. The FPL API may be temporarily unavailable — try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "fixture_outlook", Description: "Rank all 20 Premier League teams by upcoming fixture difficulty.\n\nUSE THIS WHEN the user asks: \"Who has easy fixtures?\", \"Which teams to target?\", \"Best defenders to buy for the next 5 weeks?\", or any fixture-planning question.\n\nThe window starts at the next gameweek (start_gameweek), so a finished or in-progress gameweek is never counted. Each fixture has fdr_raw (FPL's own 1-5 difficulty) and fdr (this server's blended difficulty, on a narrower range); fdr_basis explains the difference."}, func(ctx context.Context, _ *mcp.CallToolRequest, in fixtureIn) (*mcp.CallToolResult, any, error) {
		n := in.GameweeksAhead
		if n == 0 {
			n = 5
		}
		p := in.Position
		if p != "" {
			p = strings.ToUpper(p)
			if !map[string]bool{"GKP": true, "DEF": true, "MID": true, "FWD": true}[p] {
				return nil, errResult("Position must be one of: GKP, DEF, MID, FWD."), nil
			}
		}
		return nil, call(func() (any, error) { return engine.FixtureOutlook(ctx, clamp(n, 1, 10), p) }, "Failed to get fixture outlook. The FPL API may be temporarily unavailable — try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "price_predictions", Description: "Predict which FPL players are likely to rise or fall in price tonight.\n\nUSE THIS WHEN the user asks: \"Who's about to rise in price?\", \"Should I make my transfer now before prices change?\", \"Price change predictions?\", or any price-related question.\n\nBuy before a rise to gain free team value. Sell before a fall to avoid losing value."}, func(ctx context.Context, _ *mcp.CallToolRequest, _ priceIn) (*mcp.CallToolResult, any, error) {
		return nil, call(func() (any, error) { return engine.PricePredictions(ctx, 0) }, "Failed to get price predictions. The FPL API may be temporarily unavailable — try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "transfer_suggestions", Description: "Get transfer recommendations for a specific FPL team.\n\nUSE THIS WHEN the user asks: \"Who should I transfer in/out?\", \"Best transfers this week?\", \"How to improve my team?\". Prefer fpl_manager_hub for a full analysis instead.\n\nEach player to sell gets its own list of replacements, ranked independently, so the same player can top several lists but can only be bought once. Check for repeats before recommending more than one transfer.\n\nEvery option keeps the 3-per-club limit after its own transfer; options that would not are left out. club_limit_ok is false for an option that is legal alone but would make four from one club together with the top picks of the suggestions listed before it, and club_limit_note says which.\n\nEach option's fixture names the opponent by short name (opponent_id is the team ID) and gives fdr_raw (FPL's 1-5) beside the blended fdr; fdr_basis explains both."}, func(ctx context.Context, _ *mcp.CallToolRequest, in transferIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		if in.FreeTransfers == 0 {
			in.FreeTransfers = 1
		}
		return nil, call(func() (any, error) {
			out, err := engine.TransferSuggestions(ctx, in.TeamID, clamp(in.FreeTransfers, 1, 5), maxf(in.Bank, 0))
			if err != nil {
				return nil, err
			}
			return engine.WithLeagueOwnership(ctx, in.TeamID, out), nil
		}, "Failed to get transfer suggestions. Check that the team ID is correct and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "optimal_squad", Description: "Build the highest-scoring 15-man FPL squad achievable under a budget, using an exact combinatorial optimizer (branch-and-bound), not a heuristic.\n\nUSE THIS WHEN the user asks: \"Build me the best possible squad\", \"Optimal team for £100m?\", \"What's the mathematically best squad?\", or wants a from-scratch squad rather than advice on their existing one.\n\nSelects the 15-man squad (2 GKP/5 DEF/5 MID/3 FWD, max 3 per club) that maximizes projected_points: over the next 5 gameweeks, the best starting XI in a valid formation counts in full and the four bench players count at 0.1 of their projected points, since the bench only scores when a starter misses out. projected_points_basis states this in the output. It then suggests a starting XI for the target gameweek alone (starting_xi_gameweek_points), with its formation, a bench order, and a captain and vice-captain from that XI, so a player who blanks that week is benched. That XI can differ from the 5-gameweek XI behind projected_points. The captain uses captain_pick's scoring for the target gameweek. Set include_player_ids to force players into the squad (for example, to see the best squad around a player you want); the include field then gives projected_points without them and the points_cost of the constraint. An impossible set (too many in one position, more than 3 from one club, over budget, or an id also in exclude_player_ids) returns an error saying why. Considers a large but bounded candidate pool per position, so the result is near-optimal rather than certified optimal against every player in the game. budget_left_m is the money left unspent, and idle_cash_note explains it when it is 2.0m or more."}, func(ctx context.Context, _ *mcp.CallToolRequest, in optimalSquadIn) (*mcp.CallToolResult, any, error) {
		if e := validBudgetM(in.BudgetM); e != "" {
			return nil, errResult(e), nil
		}
		if e := validGW(in.Gameweek); e != "" {
			return nil, errResult(e), nil
		}
		budgetM := 100.0
		if in.BudgetM != nil {
			budgetM = *in.BudgetM
		}
		out, err := engine.OptimalSquad(ctx, algo.RoundToInt(budgetM*10), in.Gameweek, in.ExcludePlayerIDs, in.IncludePlayerIDs)
		var reqErr *algo.SquadRequestError
		if errors.As(err, &reqErr) {
			return nil, errResult(reqErr.Msg), nil
		}
		return nil, call(func() (any, error) { return out, err }, "Failed to build an optimal squad. Please try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "optimal_transfers", Description: "Find the combinatorially optimal transfers for your current FPL squad — an exact optimizer, not a heuristic single-swap suggester.\n\nUSE THIS WHEN the user asks: \"What's the best possible transfer(s) this week?\", \"Prove my transfer is optimal\", \"Should I make multiple transfers?\", or wants the mathematically best move rather than a quick suggestion. Prefer transfer_suggestions for a faster, single-swap recommendation with detailed reasoning.\n\nAuto-detects your bank, free transfers, and current squad from your team ID. Set allow_hits to also weigh paid transfers (-4 each beyond your free allowance) against their projected points gain — every option considered is returned, not just the best one, so the tradeoff is visible. Each option's projected_points is the resulting squad's best starting XI over the next 5 gameweeks plus 0.1 of the bench's projected points, as in optimal_squad (projected_points_basis states this). \"best\" means the highest net projected points, not the lowest risk: each option also has a confidence rating (high/medium/low, from the minutes and goal-involvement record of its incoming players) and one option is marked \"safest\": the highest confidence, then the smallest hit, then the most net points. When every option has the same confidence, safest_note says so. Each option gives budget_left_m; when 2.0m or more is unspent, idle_cash_note and follow_up_upgrade name the single transfer that money pays for next gameweek, scored on the same best-XI-plus-bench basis as projected_points. This may take longer than transfer_suggestions: each option is a search capped at 8 seconds, and with allow_hits set the up to 4 searches run in parallel. If a search hits its cap, that option has optimal: false and the result has partial: true, meaning a better plan may exist.\n\nSet wildcard to plan a Wildcard instead (\"Should I wildcard?\", \"Best squad for my Wildcard?\"): one search with unlimited free transfers and no hit cost, on a budget of bank plus the selling prices of your current 15, which is what FPL offers on a Wildcard. Kept players count at their selling price and incoming players at their market price. Selling prices are computed from your public transfer history. The result lists transfers_out and transfers_in, projected_gain over keeping the current squad (projected_points minus current_projected_points, on the same basis), the full squad with a starting XI, formation, bench order and captain for the target gameweek, budget_used_m and budget_left_m, and partial: true if the search hit its 8-second cap. wildcard and allow_hits cannot both be set.\n\nSet plan_horizon to 2 or 3 to plan across gameweeks (\"Should I roll my transfer?\", \"Use it now or make two next week?\"): plans lists every sequence considered, best first, each with its steps (transfers per gameweek, free transfers rolling as in FPL, bank after each step, so freed cash is spent later), net_projected_points and gain_over_keeping; plans_note gives the roll-or-use verdict and plans_basis how plans are scored, which differs from options' projected_points. Each step is a search capped at 4 seconds and steps run in sequence, so a 3-gameweek plan can take 10-15 seconds."}, func(ctx context.Context, _ *mcp.CallToolRequest, in optimalTransfersIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		if e := validGW(in.Gameweek); e != "" {
			return nil, errResult(e), nil
		}
		allowHits := in.AllowHits != nil && *in.AllowHits
		horizon := 1
		if in.PlanHorizon != nil {
			if *in.PlanHorizon < 1 || *in.PlanHorizon > algo.MaxPlanHorizon {
				return nil, errResult(fmt.Sprintf("Invalid plan_horizon. Must be between 1 and %d.", algo.MaxPlanHorizon)), nil
			}
			horizon = *in.PlanHorizon
		}
		if in.Wildcard != nil && *in.Wildcard {
			if horizon > 1 {
				return nil, errResult("wildcard and plan_horizon cannot both be set: a Wildcard rebuilds the squad in one gameweek."), nil
			}
			if allowHits {
				return nil, errResult("wildcard and allow_hits cannot both be set: a Wildcard makes every transfer free, so there are no hits to weigh."), nil
			}
			return nil, call(func() (any, error) {
				out, err := engine.OptimalWildcard(ctx, in.TeamID, in.Gameweek)
				if err != nil {
					return nil, err
				}
				return engine.WithLeagueOwnership(ctx, in.TeamID, out), nil
			}, fmt.Sprintf("Failed to plan a Wildcard for team %d. Check that the team ID is correct and try again.", in.TeamID)), nil
		}
		return nil, call(func() (any, error) {
			out, err := engine.OptimalTransferPlans(ctx, in.TeamID, in.Gameweek, horizon, allowHits)
			if err != nil {
				return nil, err
			}
			return engine.WithLeagueOwnership(ctx, in.TeamID, out), nil
		}, fmt.Sprintf("Failed to find optimal transfers for team %d. Check that the team ID is correct and try again.", in.TeamID)), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "player_comparison", Description: "Compare 2-4 FPL players head-to-head across all key metrics.\n\nUSE THIS WHEN the user asks: \"Salah vs Palmer?\", \"Compare Haaland and Watkins\", \"Which midfielder should I pick?\", or any player comparison question.\n\nNames are fuzzy-matched — partial names like \"Salah\" or \"Palmer\" work fine. Returns form, xG/90, xA/90, ICT, PPG, cost, ownership, captain score, upcoming fixtures, transfer momentum, and a verdict.\n\nPass team_id when the question is who to buy: each player then gains legality (in_squad, club_limit_ok, budget_ok, legal_buy and a note naming the sale that works), and the verdict only considers players that squad could have next gameweek, so it never recommends a fourth player from one club.\n\nPass fields to get any other bootstrap-static element field per player, verbatim (for example cost_change_start for price movement since the season began).\n\nPass include_gameweeks (e.g. 6) when season totals could hide how a player scored: each player gains gameweek_history with one row per finished gameweek (doubles summed, blanks shown) and consistency (average, median, standard deviation, hauls of 10+ and their share of the total, low scores, a profile such as steady or haul-dependent, and a plain-words summary). gameweek_history_note explains the measure."}, func(ctx context.Context, _ *mcp.CallToolRequest, in compareIn) (*mcp.CallToolResult, any, error) {
		if len(in.PlayerNames) < 2 {
			return nil, errResult("Provide at least 2 player names to compare (max 4)."), nil
		}
		if len(in.PlayerNames) > 4 {
			return nil, errResult("Can compare at most 4 players at once."), nil
		}
		if in.GameweeksAhead == 0 {
			in.GameweeksAhead = 5
		}
		if in.TeamID != nil {
			if e := validTeam(*in.TeamID); e != "" {
				return nil, errResult(e), nil
			}
		}
		if in.IncludeGameweeks < 0 || in.IncludeGameweeks > algo.MaxIncludeGameweeks {
			return nil, errResult(fmt.Sprintf("include_gameweeks must be between 1 and %d.", algo.MaxIncludeGameweeks)), nil
		}
		return nil, call(func() (any, error) {
			return engine.ComparePlayersWithOptions(ctx, in.PlayerNames, clamp(in.GameweeksAhead, 1, 10), algo.CompareOptions{
				TeamID:           in.TeamID,
				Fields:           in.Fields,
				IncludeGameweeks: in.IncludeGameweeks,
			})
		}, "Failed to compare players. Check the player names and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "live_points", Description: "Get live points for a specific FPL team during an active gameweek.\n\nUSE THIS WHEN the user asks: \"How's my team doing?\", \"Live score?\", \"Am I getting any bonus points?\", \"Any auto-subs?\". Only useful during an active gameweek when matches are being played or have just finished."}, func(ctx context.Context, _ *mcp.CallToolRequest, in teamIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		return nil, call(func() (any, error) { return engine.LivePoints(ctx, in.TeamID) }, "Failed to get live points. Check that the team ID is correct and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "manager_history", Description: "A manager's season gameweek by gameweek: points before and after hits, bench points, overall and gameweek rank, the gameweek average and highest score, chip played, captain and vice-captain, automatic substitutions, and the best captain choice in the XI with the points forgone.\n\nUSE THIS WHEN the user asks: \"How has my season gone?\", \"How many points have I left on my bench?\", \"Have my captain picks been good?\", \"When did I play my chips?\", \"How has my rank moved?\", or wants to review decision quality over the season. Run it for league rivals to compare.\n\nsummary totals hits, bench points per gameweek, captain return against the best available in the XI, chips played and rank movement. The captain return is the vice-captain's points when the captain didn't play. points_forgone counts the multiplier, so a Triple Captain week doubles it."}, func(ctx context.Context, _ *mcp.CallToolRequest, in teamIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		return nil, call(func() (any, error) { return engine.ManagerHistory(ctx, in.TeamID) },
			fmt.Sprintf("Failed to get history for team %d. Check that the team ID is correct and try again.", in.TeamID)), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "is_hit_worth_it", Description: "Analyze whether taking a -4 point hit for a transfer is worth it.\n\nUSE THIS WHEN the user asks: \"Should I take a hit?\", \"Is it worth -4 to bring in X?\", \"Hit for Haaland worth it?\". Use player_comparison first to find player IDs if needed.\n\nProjects expected points for both players over N gameweeks on the same basis as pick_xi and fpl_manager_hub: season points per game scaled by starts share, fixture difficulty, home/away, and playing chance (not form).\n\nPass team_id to also check the transfer is affordable: bank plus the outgoing player's selling price (what FPL pays you, which keeps only half of any price rise) against the incoming player's market price."}, func(ctx context.Context, _ *mcp.CallToolRequest, in hitIn) (*mcp.CallToolResult, any, error) {
		if in.PlayerOutID < 1 || in.PlayerInID < 1 {
			return nil, errResult("Player IDs must be positive integers."), nil
		}
		if in.PlayerOutID == in.PlayerInID {
			return nil, errResult("player_out_id and player_in_id must be different players."), nil
		}
		if in.TeamID != 0 {
			if e := validTeam(in.TeamID); e != "" {
				return nil, errResult(e), nil
			}
		}
		if in.GameweeksAhead == 0 {
			in.GameweeksAhead = 5
		}
		gws := clamp(in.GameweeksAhead, 1, 10)
		return nil, call(func() (any, error) {
			if in.TeamID != 0 {
				return engine.AnalyzeHitForTeam(ctx, in.TeamID, in.PlayerOutID, in.PlayerInID, gws)
			}
			return engine.AnalyzeHit(ctx, in.PlayerOutID, in.PlayerInID, gws)
		}, "Failed to analyze hit. Check that both player IDs are valid and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "manager_transfer_history", Description: "List every transfer a manager has made this season, with gameweek, players in and out, and prices, plus the purchase, market and selling price of each player in their current squad.\n\nUSE THIS WHEN the user asks: \"What transfers have I made?\", \"Did my Watkins hit pay off?\", \"What did I pay for Salah?\", \"What's my real budget?\", or wants to review past transfer decisions.\n\nSelling price is what FPL pays you for a player: the purchase price plus half of any rise since purchase, rounded down to 0.1m. Market price is what the player costs to buy now.\n\nEach transfer also shows whether it paid off: points_since_in and points_since_out over the gameweeks the incoming player was held, hit_cost, net_gain, held_gameweeks, and sold_by_wildcard. A gameweek's hit is charged to its last transfers by time, since FPL uses free transfers first. roi totals the hits, the net gain, the hits reversed within 5 gameweeks by an ordinary transfer (a hit signing sold at a Wildcard or Free Hit counts as hits_sold_by_wildcard instead), and each gameweek's transfers together (by_gameweek), which doesn't depend on which transfer took the hit."}, func(ctx context.Context, _ *mcp.CallToolRequest, in teamIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		return nil, call(func() (any, error) { return engine.TransferHistory(ctx, in.TeamID) }, fmt.Sprintf("Failed to get transfer history for team %d. Check that the team ID is correct and try again.", in.TeamID)), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "my_team", Description: "The logged-in manager's team exactly as it stands in the FPL app before the deadline: pending transfers already applied, captain and vice-captain, bench order, FPL's own purchase and selling price for each player, bank, squad value, free transfers left, the points cost of further transfers, and each chip's status, including one that is active but not yet confirmed by the deadline.\n\nUSE THIS WHEN the user asks to check a draft before confirming it: \"Review my Wildcard draft\", \"Did my transfers go through?\", \"What's my exact budget?\", \"Is my chip active?\".\n\nNeeds the optional FPL login (fpl_login in the extension settings, or FPL_MCP_LOGIN), which is off by default. Without it, or when the login has expired, it returns an error saying how to set one up; every other tool works without a login. It takes no team ID: it always reads the logged-in account's own team. With a login, every other tool also uses FPL's exact selling prices for that team instead of computing them from public data (purchase_source fpl_my_team)."}, func(ctx context.Context, _ *mcp.CallToolRequest, _ myTeamIn) (*mcp.CallToolResult, any, error) {
		if loginErr != nil {
			return nil, errResult(loginErr.Error()), nil
		}
		return nil, call(func() (any, error) { return engine.MyTeam(ctx) }, "Failed to get your team from FPL. The FPL API may be temporarily unavailable, so try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "chip_strategy", Description: "Recommend when to use each remaining FPL chip for maximum impact.\n\nUSE THIS WHEN the user asks: \"When should I use my bench boost?\", \"Best week for triple captain?\", \"Chip strategy?\", \"When to free hit?\", \"Should I wildcard?\".\n\nAuto-detects which chips are still available (handles mid-season reset after GW19). Scans up to the next 10 gameweeks, stopping at GW19 while first-half chips are in play, and scores each for every unused chip.\n\nEach recommendation has chip_score, in that chip's own units: compare it only between gameweeks for the same chip. confidence (high, medium or low) is comparable across chips: it is the recommended gameweek's margin over the same chip's next-best gameweek (margin_over_next_pct), and says how clear-cut the choice is, not how likely the chip is to pay off. next_best_gameweek and gap_to_next show the runner-up, and candidates lists the top five gameweeks with their factors (fixture count, confirmed and predicted doubles, blanks, average FDR, and squad fit). confidence_score is deprecated and equals chip_score.\n\nchip_score units: Bench Boost is the bench's projected points that gameweek (with a Wildcard still to play, the gameweek's double and fixture potential instead, since the bench will be rebuilt); Free Hit is the projected points a one-week squad adds over your best XI that gameweek (budget not applied, so an upper bound); Triple Captain is the best captain_score in your own squad, raised for a double; Wildcard is a strategic score.\n\nschedule gives every remaining chip its own gameweek, chosen jointly (schedule_basis explains how), and use_or_lose warns when the first half's chips are close to expiring after GW19.\n\nCommunity intel is checked before use: clubs not in this season's Premier League, gameweeks naming more than 10 clubs and gameweeks with no club are left out, and a source's \"confirmed\" stands only when FPL's fixture list agrees (community_intel.validation_notes says what changed). season_outlook lists doubles and blanks after the scan window from the fixture list (source fixtures) and from validated intel (source community). chip_plays gives every gameweek's chip plays in order; chip_plays_by_gw is deprecated. Pass league_id to see each rival's remaining chips. current_gameweek is FPL's current gameweek and planning_gameweek the next deadline's, with the same meaning in every tool; the older gameweek field is kept for compatibility."}, func(ctx context.Context, _ *mcp.CallToolRequest, in chipIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		if in.LeagueID != nil {
			if e := validLeague(*in.LeagueID); e != "" {
				return nil, errResult(e), nil
			}
		} else if id, e := d.league(0); e == "" {
			in.LeagueID = &id
		}
		return nil, call(func() (any, error) { return engine.ChipStrategyWith(ctx, in.TeamID, in.LeagueID) }, "Failed to get chip strategy. Check that the team ID is correct and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "rival_tracker", Description: "Analyze your mini-league rivals and get strategies to beat them.\n\nUSE THIS WHEN the user asks: \"How do I beat my rivals?\", \"What's my mini-league looking like?\", \"What players do my rivals have?\", \"Show me my league standings\", or any rival/league question.\n\nCompares your squad against nearby rivals (ranked within three places), or against the rivals you choose with rival_team_ids or target_ranks (for example [1, 2, 3] to chase the leaders), finds differentials (players you have that they don't), identifies rival weaknesses, predicts their likely next transfers, and suggests counter-strategies. You and every rival also get gameweek_points (each gameweek before and after hits) and chips_used with gameweeks, so score trends and chip timing can be compared. Every rival row has the same keys: recent_transfers and transfer_prediction are filled for the two closest rivals (details_included true) and null for the rest. current_gameweek is FPL's current gameweek and planning_gameweek the next deadline's, with the same meaning in every tool; the older gameweek field is kept for compatibility.\n\nThe user needs their league ID (from the mini-league URL: fantasy.premierleague.com/leagues/LEAGUE_ID/standings/c) and their team ID."}, func(ctx context.Context, _ *mcp.CallToolRequest, in rivalIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.LeagueID, e = d.league(in.LeagueID); e != "" {
			return nil, errResult(e), nil
		}
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		if e := validRivalSelection(in); e != "" {
			return nil, errResult(e), nil
		}
		sel := algo.RivalSelection{TeamIDs: in.RivalTeamIDs, TargetRanks: in.TargetRanks}
		return nil, call(func() (any, error) { return engine.RivalAnalysisWith(ctx, in.LeagueID, in.TeamID, sel) }, "Failed to analyze rivals. Check that the league ID and team ID are correct and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "league_analyzer", Description: "Predict who will win a mini-league based on current form, squad quality, and chips remaining.\n\nUSE THIS WHEN the user asks: \"Who's going to win my league?\", \"League predictions\", \"Who's the favourite?\", \"Analyze league standings\", \"Win probability\", or any question about league-wide chances WITHOUT needing a specific team ID.\n\nDoes NOT require the user's team ID — just the league ID. Pass team_id to add the caller's own row: rank, points_gap_to_leader, required_ppg_over_leader, win_probability, and gaps to every other manager with the points per gameweek needed to catch each one ahead.\n\nwin_probabilities has a row for every manager on the first standings page (up to 50). They come from a Monte Carlo of the rest of the season: each manager's remaining gameweeks are drawn from the mean and spread of their own net scores this season (leaving out Bench Boost, Triple Captain and Free Hit weeks), blended with the league average, plus a fixed allowance per unused chip. Each row also has top_n_probability, the chance of finishing in the top top_n places (default 5, set with top_n), and expected_rank, the mean finishing position. win_probability_method states the model in full. A league bigger than one page is flagged in standings_note. The top 10 also get a detailed row with squad quality, chips, momentum, team value and injured starters; those are information and do not enter the probabilities.\n\nThe league ID is in the mini-league URL: fantasy.premierleague.com/leagues/LEAGUE_ID/standings/c\n\ncurrent_gameweek is FPL's current gameweek and planning_gameweek the next deadline's, with the same meaning in every tool; the older gameweek field is kept for compatibility."}, func(ctx context.Context, _ *mcp.CallToolRequest, in leagueIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.LeagueID, e = d.league(in.LeagueID); e != "" {
			return nil, errResult(e), nil
		}
		if in.TeamID != nil {
			if e := validTeam(*in.TeamID); e != "" {
				return nil, errResult(e), nil
			}
		} else if id := d.quietTeam(ctx); id != 0 {
			in.TeamID = &id
		}
		topN := 0
		if in.TopN != nil {
			if *in.TopN < 1 || *in.TopN > 50 {
				return nil, errResult("Invalid top_n. Must be between 1 and 50."), nil
			}
			topN = *in.TopN
		}
		return nil, call(func() (any, error) {
			return engine.AnalyzeLeagueWith(ctx, in.LeagueID, algo.LeagueOptions{CallerID: in.TeamID, TopN: topN})
		}, "Failed to analyze league. Check that the league ID is correct and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "squad_scout", Description: "Deep scout report using FPL's hidden data fields most managers don't know about.\n\nUSE THIS WHEN the user asks: \"Any hidden insights?\", \"Set piece takers?\", \"Suspension risks?\", \"What does FPL's own data say?\", or for a deeper dive beyond what fpl_manager_hub provides.\n\nSurfaces: blank GW warnings, FPL's ep_next field (which in 2026-27 FPL sets equal to form, so it is recent form and not a projection; the report's ep_note says so), set piece duties, yellow card suspension risks, ICT breakdown, points per million rankings."}, func(ctx context.Context, _ *mcp.CallToolRequest, in teamIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		return nil, call(func() (any, error) { return engine.SquadScout(ctx, in.TeamID) }, "Failed to scout squad. Check that the team ID is correct and try again."), nil
	})
	mcp.AddTool(s, &mcp.Tool{Name: "fpl_manager_hub", Description: "Complete FPL intelligence report for a manager's team. THIS IS THE BEST STARTING POINT.\n\nUSE THIS FIRST when the user provides their team ID or asks for a full analysis. It auto-detects bank balance, free transfers, chips, and squad — then runs ALL analyses in parallel: captain pick, transfers, fixtures, differentials, price risks, and squad health. season_summary.total_points and avg_points_per_gw are net of transfer hits, matching manager_status.total_points and FPL's table; gross_points, transfer_cost_total and gameweek_breakdown show the hits. It also reports the next deadline (UTC) with time remaining and whether the current and next gameweeks are upcoming, in progress or finished. current_gameweek is FPL's current gameweek and planning_gameweek the next deadline's, with the same meaning in every tool; the older gameweek field is kept for compatibility.\n\nEach squad player has projected_points, this server's next-gameweek estimate (season points per game scaled by starts share, fixture difficulty, venue and chance of playing; projected_points_basis states it). The suggested bench order and the captain_choice tiebreak use it. suggested_lineup is pick_xi's own line-up for the squad (formation, XI, bench and changes_from_your_xi); misselection_warning is set when the current XI scores more than half a point below it. differential_targets leaves out players already in the squad. Targets from a club the squad already has three of are ranked after the ones it can buy directly: they carry demoted_for_club_limit and a club_limit_note, and score_rank keeps their place by score alone. ep_next is FPL's raw field and is deprecated here: in 2026-27 FPL sets it equal to form, so do not read it as a projection.\n\nThe user only needs to provide their team ID (the number in their FPL URL: fantasy.premierleague.com/entry/TEAM_ID/event/...)."}, func(ctx context.Context, _ *mcp.CallToolRequest, in hubIn) (*mcp.CallToolResult, any, error) {
		var e string
		if in.TeamID, e = d.team(ctx, in.TeamID); e != "" {
			return nil, errResult(e), nil
		}
		if in.GameweeksAhead == 0 {
			in.GameweeksAhead = 5
		}
		return nil, call(func() (any, error) {
			return engine.ManagerHub(ctx, in.TeamID, clamp(in.GameweeksAhead, 1, 10))
		}, fmt.Sprintf("Failed to analyze team %d. Check that the team ID is correct and try again.", in.TeamID)), nil
	})
	addResources(s, client, time.Now)
	addBrowsingResources(s, client)
	addCalibrationResource(s, calibrationPath())
	addPrompts(s)
	addPlanningPrompts(s)
	s.AddReceivingMiddleware(listCacheMiddleware)
	return s
}

func maxf(v, lo float64) float64 {
	if v < lo {
		return lo
	}
	return v
}

// addResources registers the read-only resources. now is the clock for
// fpl://status's deadline countdown, injectable so tests are deterministic.
func addResources(s *mcp.Server, c *fpl.Client, now func() time.Time) {
	s.AddResource(&mcp.Resource{URI: "fpl://status", Name: "status", Title: "Gameweek status", Description: "Current FPL gameweek status: current and next gameweek state, the next deadline (UTC) with time remaining, and season progress.", MIMEType: "application/json"}, func(ctx context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		b, e := c.Bootstrap(ctx)
		if e != nil {
			return nil, e
		}
		// The same helper fpl_manager_hub uses, so the two can't disagree.
		v, _ := json.MarshalIndent(fpl.StatusAt(b, now()), "", "  ")
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: "fpl://status", MIMEType: "application/json", Text: string(v)}}}, nil
	})
	s.AddResource(&mcp.Resource{URI: "fpl://teams", Name: "teams", Title: "Premier League teams", Description: "All 20 Premier League teams with short names and IDs.", MIMEType: "application/json"}, func(ctx context.Context, _ *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
		b, e := c.Bootstrap(ctx)
		if e != nil {
			return nil, e
		}
		type teamBrief struct {
			ID        int    `json:"id"`
			Name      string `json:"name"`
			ShortName string `json:"short_name"`
		}
		teams := make([]teamBrief, len(b.Teams))
		for i, t := range b.Teams {
			teams[i] = teamBrief{ID: t.ID, Name: t.Name, ShortName: t.ShortName}
		}
		sort.Slice(teams, func(i, j int) bool { return teams[i].Name < teams[j].Name })
		v, _ := json.MarshalIndent(teams, "", "  ")
		return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: "fpl://teams", MIMEType: "application/json", Text: string(v)}}}, nil
	})
}

func userMessage(text string) *mcp.GetPromptResult {
	return &mcp.GetPromptResult{Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}}}
}

// teamIDArg is the team_id argument shared by the team-scoped prompts.
var teamIDArg = &mcp.PromptArgument{
	Name:        "team_id",
	Title:       "FPL team ID",
	Description: "Your FPL team ID: the number after /entry/ in your team's Points page URL, e.g. 1234567 in fantasy.premierleague.com/entry/1234567/event/5.",
	Required:    true,
}

// addPrompts registers the pre-built prompts that appear in Claude Desktop's
// prompt selector, helping new users discover what the server can do. Each
// one just tells the model which tool to call and what to cover in its
// response — the actual analysis still comes from the tool call.
func addPrompts(s *mcp.Server) {
	s.AddPrompt(&mcp.Prompt{
		Name:        "analyze_my_fpl_team",
		Title:       "Analyze my FPL team",
		Description: "Comprehensive analysis of an FPL manager's team — squad health, captain pick, transfers, fixtures, and price risks.",
		Arguments:   []*mcp.PromptArgument{teamIDArg},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return userMessage(fmt.Sprintf(
			"Use the fpl_manager_hub tool with team_id %s to pull a full intelligence "+
				"report for my FPL team. Then give me a comprehensive analysis covering:\n"+
				"1. Squad health — any injured, doubtful, or poor-form starters I should worry about\n"+
				"2. Captain recommendation — who should I captain and why\n"+
				"3. Transfer priorities — which players should I sell and who are the best replacements\n"+
				"4. Fixture outlook — which of my players have great or terrible upcoming fixtures\n"+
				"5. Price change risks — am I about to lose value on anyone\n"+
				"6. Overall verdict — a 1-paragraph summary of my team's state and the single most important action to take this gameweek",
			req.Params.Arguments["team_id"])), nil
	})

	s.AddPrompt(&mcp.Prompt{
		Name:        "who_should_i_captain",
		Title:       "Who should I captain?",
		Description: "Get captain pick recommendations with detailed reasoning for this gameweek.",
	}, func(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return userMessage(
			"Use the captain_pick tool to get the top 5 captain recommendations for this gameweek. " +
				"Then explain the results to me in plain English:\n" +
				"- Who is the #1 pick and why?\n" +
				"- What makes them stand out (xG, fixtures, form, penalties)?\n" +
				"- Is there a high-risk high-reward differential captain option?\n" +
				"- Any injury flags or rotation risks I should be aware of?\n" +
				"Give me a clear final recommendation with your confidence level."), nil
	})

	s.AddPrompt(&mcp.Prompt{
		Name:        "find_differential_picks",
		Title:       "Find differential picks",
		Description: "Find underowned gems that most FPL managers are missing.",
		Arguments: []*mcp.PromptArgument{{
			Name:        "max_ownership",
			Title:       "Maximum ownership %",
			Description: "Only show players owned by at most this percentage of managers. Defaults to 10.",
		}},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		maxOwnership := req.Params.Arguments["max_ownership"]
		if maxOwnership == "" {
			maxOwnership = "10"
		}
		return userMessage(fmt.Sprintf(
			"Use the differential_finder tool with max_ownership_pct %s to find "+
				"underowned players who are outperforming their ownership. Then:\n"+
				"- Highlight the top 3 differentials I should seriously consider\n"+
				"- For each one, explain WHY they're flying under the radar\n"+
				"- Rate their upcoming fixtures\n"+
				"- Tell me if they're a short-term punt or a long-term hold\n"+
				"- Flag any risks (rotation, tough fixtures coming, underlying stats not matching output)\n"+
				"I want players that can give me a real rank boost.",
			maxOwnership)), nil
	})

	s.AddPrompt(&mcp.Prompt{
		Name:        "plan_my_transfers",
		Title:       "Plan my transfers",
		Description: "Get transfer suggestions based on your current squad and upcoming fixtures.",
		Arguments:   []*mcp.PromptArgument{teamIDArg},
	}, func(_ context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return userMessage(fmt.Sprintf(
			"Use the transfer_suggestions tool with team_id %s to analyze my squad "+
				"and suggest transfers. Then walk me through the plan:\n"+
				"1. Who are the weakest links in my squad and why?\n"+
				"2. What are the best replacements and what makes them better?\n"+
				"3. Should I take a hit (-4 points) for an extra transfer or save it?\n"+
				"4. Are any suggested transfers also good for upcoming fixture swings?\n"+
				"5. Are any targets about to rise in price (buy now vs. wait)?\n"+
				"Give me a clear action plan: exactly which transfers to make and in what order.",
			req.Params.Arguments["team_id"])), nil
	})

	s.AddPrompt(&mcp.Prompt{
		Name:        "price_change_alert",
		Title:       "Price change alert",
		Description: "Check which players are about to rise or fall in price tonight.",
	}, func(_ context.Context, _ *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
		return userMessage(
			"Use the price_predictions tool to check tonight's likely price changes. " +
				"Then give me a briefing:\n" +
				"- Which players are most likely to RISE in price tonight?\n" +
				"- Which players are most likely to FALL?\n" +
				"- Do I need to rush any transfers through before the price change?\n" +
				"- Are any of the risers worth buying even if I wasn't planning a transfer?\n" +
				"- Are any of the fallers players I should panic-sell?\n" +
				"Keep it actionable — tell me exactly what to do before tonight's deadline."), nil
	})
}
