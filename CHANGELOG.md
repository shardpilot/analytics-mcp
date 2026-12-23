# Changelog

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
