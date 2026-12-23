# ShardPilot Analytics MCP server

A read-only Model Context Protocol server for ShardPilot analytics. It runs
over stdin and stdout and sends logs to stderr.

## Install and run your first query

1. With Go 1.27.5 or later, install the server from the tagged Go module.

   ```sh
   go install github.com/shardpilot/analytics-mcp/cmd/analytics-mcp@v0.3.0
   ```

2. In the ShardPilot console, open **Integrations → Agent & keys** and create a
   key (prefix `sp_live_`, scope `analytics:read`). It reads the analytics of one
   app. Keep it in your MCP client's secret configuration.
3. Add the server to your MCP client's configuration. Supply the executable's
   absolute path and the scope identifiers for your app and environment.

   ```json
   {
     "mcpServers": {
       "shardpilot-analytics": {
         "command": "/absolute/path/to/analytics-mcp",
         "env": {
           "ANALYTICS_BASE_URL": "https://app.shardpilot.com/api/analytics",
           "ANALYTICS_API_KEY": "REPLACE_WITH_YOUR_ANALYTICS_READ_KEY",
           "ANALYTICS_WORKSPACE_ID": "YOUR-WORKSPACE-ID",
           "ANALYTICS_APP_ID": "YOUR-APP-ID",
           "ANALYTICS_ENVIRONMENT_ID": "YOUR-ENVIRONMENT-ID"
         }
       }
     }
   }
   ```

4. Restart the client, discover the tools, and run `list_pack_catalog` with
   an empty argument object. It returns the measures and dimensions available
   in the configured app and environment. To query a different scope, supply
   the corresponding `workspace_id`, `app_id`, or `environment_id` arguments.

An agent that connects a game calls `get_game_standard` after every build,
until `open` and `questions` are 0.

`ANALYTICS_BASE_URL` is the address of the reads. The server exchanges the key at
the root of the same host, with `POST /v1/auth/api-key/exchange`; a proxy of your
own has to pass both. A redirect is refused, and so is plain `http://` to any host
but your own machine: the key goes only to the host that you set.

## Optional settings

`analytics-mcp help` lists every setting and `analytics-mcp version` prints the
version.

- `LOG_LEVEL` accepts `debug`, `info`, `warn`, or `error`. The default is `info`.
- `ANALYTICS_HTTP_TIMEOUT` defaults to `15s`.
- `ANALYTICS_MAX_RESPONSE_BYTES` defaults to 32 MiB.

The [query tools](openapi/analytics-query.v1.yaml) and
[metadata tools](openapi/analytics-metadata.v1.yaml) describe the published GET
routes and inputs. Tool results carry the Analytics API's JSON responses.

See [security reporting](SECURITY.md) and [release notes](CHANGELOG.md).
[Apache-2.0 license](LICENSE) · [Notice](NOTICE)
