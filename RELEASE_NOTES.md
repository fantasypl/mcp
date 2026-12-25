Planning tools now see what you have already done this week. `pick_xi` uses your own `my_team` squad, so a transfer you have made is no longer missing from the line-up, and `is_hit_worth_it` stops charging a 4-point hit for a move your free transfer covers. When something fails, the error now says why: FPL being down or slow is no longer reported as a wrong team ID, and a refused login names the reason. Results from `my_team` and `fpl_manager_hub` also say which version of the server produced them.

## Fixed

- **`pick_xi` ignored pending transfers** ([#82](https://github.com/fantasypl/mcp/pull/82)): before a deadline the target gameweek has no picks, so `pick_xi` used the last deadline's squad and could start a player you had sold. For your own team it now reads `my_team`. For any other team, or when `my_team` cannot be used, `pending_transfers_applied` is `false` and `note` says why.
- **`is_hit_worth_it` always charged 4 points** ([#83](https://github.com/fantasypl/mcp/pull/83)): with a team ID it now charges 0 when your `my_team` state shows a free transfer left or an unlimited chip, and says so (`free_transfer`, `hit_cost_basis`). For any other team the 4 points stay and `hit_cost_basis` is `assumed_paid_transfer`, because public data cannot see this week's transfers.
- **Errors blamed the team ID** ([#85](https://github.com/fantasypl/mcp/pull/85)): only a 404 now says to check the ID. A server error or rate limit names its HTTP status, and a timeout or cancellation says so.
- **Login refusals gave no reason** ([#84](https://github.com/fantasypl/mcp/pull/84)): a refusal now names the OAuth code, and when FPL's API rejects the login token twice the error names the status. A failed save of the rotated refresh token is logged instead of ignored. This makes the next refusal diagnosable; it does not claim to fix every cause.

## Added

- **`server_version`** ([#86](https://github.com/fantasypl/mcp/pull/86)) on `my_team` and `fpl_manager_hub`, so a stale install is easy to spot. A local build that is not stamped reports `dev`.

## Not in this release

`captain_pick` and `fpl_manager_hub` may still read the last deadline's picks when you ask for a team with pending transfers. That is a follow-up.
