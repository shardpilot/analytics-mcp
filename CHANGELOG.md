# Changelog

## v0.4.0

- Read ShardPilot analytics through 58 MCP tools. The six new ones:
  - `list_game_answers` lists the named reads available for a game, their
    columns, accepted inputs, example questions, and the game's local date.
  - `get_game_answer` reads a named game answer with the dates, windows,
    platform, country, version, or grouping listed for that read — including
    `money` (earnings and advertising costs over 1–31 closed days, with
    missing amounts treated as unknown), `first_minutes` (early play from
    first open), `crash_players` (distinct affected players), and `crashes`
    (crash reports).
  - `explore_ask` finds where players leave across chosen milestones in
    English or Russian, matching described steps against events measured in
    that game and environment (`step_events`) before counting drop-off
    (`where_they_leave`).
  - `get_explore` opens a saved sequence link and reports its counts and
    sampling.
  - `get_acquisition_creatives` compares ad creatives and campaign days over
    1–92 dates and reports install overlap.
  - `get_silent_players` reads new Android players with no install source
    over 28 days, overall and on the newest version.
- Every tool from v0.3.0 keeps its name and all prior inputs. Nine existing
  tools accept additional optional inputs: `list_signals` adds `question_of`
  for a visible marked signal's opening question, and eight query tools
  (`get_acquisition_report`, `get_campaign_advice`, `get_levels`,
  `get_link_results`, `get_runtime_first_days`,
  `get_runtime_play_store_metrics`, `get_runtime_property_distribution`,
  `get_starts`) add optional filters, date bounds, breakdowns, or extra
  detail.

## v0.3.0

- The server works with the public address of the Analytics API. Set
  `ANALYTICS_BASE_URL` to `https://app.shardpilot.com/api/analytics`. Earlier
  versions exchanged the key behind that path, where every key is refused.
- A redirect is an error now, and so is plain `http://` to any host but your own
  machine, so the key goes only to the host that you set, and never unencrypted
  over a network.
- Read ShardPilot analytics through 52 MCP tools. The seven new ones:
  - `get_game_standard` checks which of the ten things that every game sends
    arrive from yours, what to repair, and which events of your own only look
    like one. An agent that connects a game can call it after every build.
  - `get_campaign_advice` says for each paid campaign of the last 14 days
    whether to stop or to keep it, or how many players are still missing for an
    answer.
  - `get_link_results` reads what each of your Google Play links brought: opens,
    new players and who came back.
  - `get_starts` reads how often your game was started and how many starts were
    played.
  - `get_levels` reads how far players get through the levels: who started, who
    won, who left, and where they stop.
  - `get_test_installs` lists the newest installs of your test builds with what
    Google Play said about their source.
  - `get_attribution_sources` reads when Google Play and the Google Ads costs
    were heard last.
- `get_acquisition_report` no longer takes `replay_click_days` and
  `replay_view_hours`: the service refuses both. Leave them out of your calls.
  The other tools of v0.2.0 keep their names and inputs.
- `analytics-mcp help` and `analytics-mcp version` answer without any setting.
  A server that `go install` built tells its client the installed version; before
  it said `dev`.

## v0.2.0

- Read ShardPilot analytics through 45 MCP tools. The seven new ones:
  - `get_acquisition_report` reads installations, revenue and ad spend by the
    day of the ad account.
  - `get_runtime_first_days` reads how far new players get in their first 24
    hours and how many come back.
  - `get_runtime_play_store_metrics` reads daily installs, uninstalls and
    active devices from Google Play.
  - `get_tracking_plan_activity` reads which planned events arrive.
  - `list_app_shared_rules` and `get_shared_rule_environment` read the shared
    alert rules that reach an app.
  - `list_dashboard_digests` lists the digests of dashboards and their latest
    results.
- Every whole-number input names its complete range in its description.
- Tool and input descriptions are rewritten for agents in a quarter of the words.
- The tools of v0.1.0 keep their names and inputs. Ten of them take more
  filters, for example a segment, a platform or a time range.

## v0.1.0

- Read ShardPilot analytics through 38 MCP tools carried over standard input
  and output.
- Authenticate with an analytics read key and use optional default scope
  identifiers for tool calls.
- Build from Go source. The included OpenAPI files describe the published
  tool routes and inputs.
