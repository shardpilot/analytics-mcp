# ShardPilot Analytics MCP server

A read-only Model Context Protocol server for ShardPilot analytics. It runs
over stdin and stdout and sends logs to stderr.

## Install and run your first query

1. With Go 1.27.4 or later, install the server from the tagged Go module.

   ```sh
   go install github.com/shardpilot/analytics-mcp/cmd/analytics-mcp@v0.1.0
   ```

2. In the ShardPilot console, open **Agent & keys** and create a key with
   analytics read access (prefix `spak_`). Keep it in your MCP client's secret configuration.
   Ask your ShardPilot administrator for an Analytics API origin that serves
   both the key exchange and the read API.
3. Add the server to your MCP client's configuration. Supply the executable's
   absolute path and the scope identifiers for your app and environment.

   ```json
   {
     "mcpServers": {
       "shardpilot-analytics": {
         "command": "/absolute/path/to/analytics-mcp",
         "env": {
           "ANALYTICS_BASE_URL": "https://YOUR-ANALYTICS-ORIGIN",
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

## Optional settings

- `LOG_LEVEL` accepts `debug`, `info`, `warn`, or `error`. The default is `info`.
- `ANALYTICS_HTTP_TIMEOUT` defaults to `15s`.
- `ANALYTICS_MAX_RESPONSE_BYTES` defaults to 32 MiB.

The [query tools](openapi/analytics-query.v1.yaml) and
[metadata tools](openapi/analytics-metadata.v1.yaml) describe the published GET
routes and inputs. Tool results carry the Analytics API's JSON responses.

See [security reporting](SECURITY.md) and [release notes](CHANGELOG.md).
[Apache-2.0 license](LICENSE) · [Notice](NOTICE)
