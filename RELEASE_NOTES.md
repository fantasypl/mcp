Running tools in parallel no longer loses results, and the chip, rival and transfer tools give consistent answers. `optimal_transfers` can now plan two or three gameweeks ahead, so you can see whether to roll a free transfer or use it now. Also new: league top-N odds, a joint chip schedule with a use-or-lose warning, and the hub showing `pick_xi`'s full line-up. Every tool now projects players the same way, which is more accurate in backtests and changes some optimiser picks. `ep_next` and `confidence_score`, deprecated in v0.3.0, are removed, and `transfer_suggestions`' `fixture.opponent` is now a team name.

## Fixed

- **Parallel calls returned nothing** ([#75](https://github.com/fantasypl/mcp/pull/75)): when several tools fetched the same FPL data at once, the shared request was tied to the first caller. `fpl_manager_hub` cancels its requests when it returns, so `manager_history` or `league_analyzer` running alongside it failed. The shared request now outlives any one caller.
- **Hub differentials** ([#75](https://github.com/fantasypl/mcp/pull/75)): no longer recommend players you already own. A target ranked down for the 3-per-club limit now says so (`demoted_for_club_limit`) and keeps its place by score (`score_rank`).
- **Chip intel and scores** ([#75](https://github.com/fantasypl/mcp/pull/75)): community double and blank predictions are checked before use. Clubs not in this season's league, gameweeks naming no club or more than ten, and pages from another season are left out. "Confirmed" stands only when FPL's fixture list agrees, and `validation_notes` says what changed. `season_outlook` now includes predicted doubles and blanks beyond the scan window. Bench Boost scores your bench's projected points; Free Hit scores the points a one-week squad would add over your best XI; Triple Captain picks from your own squad.
- **Rivals** ([#75](https://github.com/fantasypl/mcp/pull/75)): when you are behind, a differential haul "narrows the gap" instead of "widening" it. Every rival row now has the same keys, and `chips_remaining` is `[]` instead of null.
- **Fixture difficulty** ([#75](https://github.com/fantasypl/mcp/pull/75)): the same fixture read 1.8 in the hub and 3 in `pick_xi`, because one figure was blended and the other raw. Every output now shows both (`fdr_raw` beside `fdr`), and `fdr_basis` explains them.
- **Transfers** ([#75](https://github.com/fantasypl/mcp/pull/75)): `transfer_suggestions` names opponents instead of giving team IDs. `manager_transfer_history` no longer counts a Wildcard sale as a reversed hit. `my_team` showed a 4-point cost with free transfers left; it now reports the hit you will actually pay. In `optimal_transfers`, when every option has the same confidence, `safest` is the option with the smallest hit, and every option reports the money it leaves unspent.
- **Hub line-up** ([#75](https://github.com/fantasypl/mcp/pull/75)): the hub only reordered the bench. It now shows `pick_xi`'s full line-up and warns when your current XI is misselected.
- **Elo capture** ([#74](https://github.com/fantasypl/mcp/pull/74)): `fplctl elo-capture` no longer overwrites the last good file with an empty one when clubelo.com refuses every request.

## Added

- **Multi-gameweek transfer plans** ([#75](https://github.com/fantasypl/mcp/pull/75)): `optimal_transfers` with `plan_horizon: 2` or `3` lists every sequence of transfers, best first. Free transfers roll over as in FPL, and money freed in one week is spent in the next. `plans_note` answers roll-or-use, and `gain_over_keeping` compares each plan with making no transfers.
- **Top-N league odds** ([#75](https://github.com/fantasypl/mcp/pull/75)): `league_analyzer` gives each manager `top_n_probability` (top 5 by default; set `top_n`) and `expected_rank`. Win probabilities are unchanged.
- **Chip schedule** ([#75](https://github.com/fantasypl/mcp/pull/75)): `chip_strategy` gives each remaining chip its own gameweek in `schedule`, and `use_or_lose` warns when first-half chips are about to expire after GW19. `chip_plays` lists every gameweek's chip plays in order.
- **Clear gameweeks** ([#75](https://github.com/fantasypl/mcp/pull/75)): `current_gameweek` and `planning_gameweek` mean the same thing in the hub, `chip_strategy`, `rival_tracker` and `league_analyzer`.
- **Idle cash** ([#75](https://github.com/fantasypl/mcp/pull/75)): when 2.0m or more is left unspent, `optimal_transfers` names the follow-up transfer that money would pay for (`follow_up_upgrade`), and `optimal_squad` explains it (`idle_cash_note`).

## Changed

- **One projection everywhere** ([#75](https://github.com/fantasypl/mcp/pull/75)): `optimal_squad`, `optimal_transfers` and `is_hit_worth_it` used a form-weighted projection, so a regular on a cold run, such as Haaland at 6.5 points per game, came out at 3.7 a game. They now use the same basis as `pick_xi` and the hub: points per game scaled by the share of games started. We tested it on 10 past gameweeks (GW29–38, 3,636 player-weeks): average error fell from 2.14 to 1.96 points, and it was better in every one of the ten. Optimiser picks change accordingly.
- **Chip scores** are in projected points (Bench Boost, Free Hit) or `captain_score` (Triple Captain), so recommended weeks can move. The joint chip search no longer lets one chip's larger numbers decide the others' weeks.
- **`transfer_suggestions` `fixture.opponent`** is now the opponent's short name. The team ID is in `opponent_id`.

## Removed

- **`ep_next`** from `fpl_manager_hub`, `captain_pick`, `player_comparison` and `squad_scout`, as announced in v0.3.0. Use `projected_points`. `squad_scout` also drops `ep_this`, `ep_note`, `ep_captain_suggestion` and `ep_rankings`, and ranks set-piece targets outside your squad by `form`. `player_comparison` still returns FPL's raw `ep_next` if you ask for it with `fields`.
- **`chip_strategy` `confidence_score`**, as announced in v0.3.0. Use `chip_score` and `confidence`.

## Deprecated

- `gameweek` on the hub, `chip_strategy`, `rival_tracker` and `league_analyzer`: use `current_gameweek` or `planning_gameweek`. Removed in v0.5.0.
- `chip_strategy` `chip_plays_by_gw`: use `chip_plays`. Removed in v0.5.0.

## Upgrade notes

- Replace any use of `ep_next` with `projected_points`, and `confidence_score` with `chip_score`.
- If you read a team ID from `transfer_suggestions`' `fixture.opponent`, read `opponent_id` instead.
- Expect `optimal_squad`, `optimal_transfers` and `is_hit_worth_it` to suggest different players than in v0.3.0, because the projection has changed.
- A 3-gameweek `plan_horizon` takes 10–15 seconds. Ask for it only when roll-or-use is the question.

## Known limitations

- **Not tested against the live FPL API.** Everything is tested on stored FPL data and stubs.
- **Community intel source**: the remaining premierleague.com page could not be confirmed as a 2026-27 article. If chip predictions look wrong, check it first.
- **Free Hit scores ignore the budget**, so they are an upper bound. The bias is the same every week, so they still rank weeks fairly.
- **`captain_score` still weights `ep_next`** internally, so it counts form twice in 2026-27. Changing it needs its own backtest.
- **clubelo.com** refuses automated requests with 403, so Elo captures keep the last good file.

## Install

Download the `.mcpb` bundle for your platform below and install it in Claude Desktop, or run:

```bash
go install github.com/fantasypl/mcp/cmd/fpl-mcp@v0.4.0
```

See [README.md](https://github.com/fantasypl/mcp/blob/main/README.md) for setup and [CHANGELOG.md](https://github.com/fantasypl/mcp/blob/main/CHANGELOG.md) for the complete history.
