# MCPHub

**Open-source infrastructure for discovering, securing and operating MCP servers.**

[![CI](https://github.com/jana-han/MCPHub-MCP-Server-Registry/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/jana-han/MCPHub-MCP-Server-Registry/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache_2.0-blue)](LICENSE)

Register your MCP servers once. Give each AI agent one URL and one key. MCPHub shows the agent only
the tools you granted it, adds the upstream credentials, and logs every call.

```text
 agents                         MCPHub                              MCP servers
┌──────────────┐   ┌──────────────────────────────────┐   ┌─────────────────────┐
│ support      │──▶│ /mcp   key ▶ rate ▶ grant ▶ call │──▶│ crm      (API key)  │
│ finance      │──▶│                                  │──▶│ payments (API key)  │
└──────────────┘   │ /api   servers, tools, agents,   │──▶│ calendar            │
 admins ──────────▶│ /      grants, log, health       │   └─────────────────────┘
                   └──────────────────────────────────┘
```

Status: early (0.1). It works and is tested end to end, but has not been run in production.

## Why not just a directory

A directory helps you find a server. MCPHub covers what happens after that:

- **Deny by default.** An agent sees nothing until you grant it a server or a single tool.
- **Tools cannot change behind your back.** A server can rewrite a tool's description after you
  trusted it, and so steer your agent. MCPHub blocks a new or changed tool until an admin approves
  that exact definition.
- **Agents never hold upstream credentials.** They are encrypted at rest, never returned by the
  API, and not sent on to a redirect target.
- **No blind retries.** A call that may have run is not repeated, and the agent is told whether it
  may have run. A second refund is worse than an error.
- **Revocation takes effect on the next request,** even in an open session.

## Try it

You need Docker.

```bash
export MCPHUB_ADMIN_TOKEN=$(openssl rand -hex 32) MCPHUB_SECRET_KEY=$(openssl rand -hex 32)
```

```bash
docker compose -f deployments/docker-compose.yml up --build -d
```

Keep both values: without the secret key, stored credentials cannot be read. Open
<http://localhost:8080>, sign in with the admin token, and register the bundled demo server:
slug `shop`, URL `http://demo-server:9000/mcp`. Then create an agent and grant it
`lookup_customer`.

Binaries are on the [releases page](https://github.com/jana-han/MCPHub-MCP-Server-Registry/releases),
and the image is `ghcr.io/jana-han/mcphub`.

Or run it from source, with Go 1.26 or later, and the same two variables set:

```bash
go run ./examples/demo-server &
go run ./cmd/mcphub
```

With those running, this script registers the demo server, grants one of its two tools, and shows
the other being blocked:

```bash
cd sdk/typescript && npm ci && npx tsx ../../examples/support-agent.mts
```

## Connect an agent

Any MCP client that supports streamable HTTP works. Point it at `/mcp` with the agent's key:

```json
{
  "mcpServers": {
    "mcphub": {
      "type": "http",
      "url": "http://localhost:8080/mcp",
      "headers": { "Authorization": "Bearer mcph_..." }
    }
  }
}
```

Tools are named `<server>__<tool>`, for example `shop__lookup_customer`.

## TypeScript SDK

In [`sdk/typescript`](sdk/typescript); not on npm yet.

```ts
const admin = new McpHubAdmin({ baseUrl, token: process.env.MCPHUB_ADMIN_TOKEN! });
await admin.registerServer({
  slug: "crm",
  url: "https://crm.example.com/mcp",
  auth: { header: "Authorization", value: `Bearer ${process.env.CRM_TOKEN}` },
});
const { apiKey } = await admin.createAgent({ name: "support", ratePerMinute: 60 });
await admin.setGrants("support", "crm", ["lookup_customer"]);

const agent = await connectAgent({ baseUrl, apiKey }); // a standard MCP client
```

The REST API behind it is in [docs/api.md](docs/api.md).

## Configuration

| Variable | Default | |
| --- | --- | --- |
| `MCPHUB_ADMIN_TOKEN` | required | Signs in to the API and dashboard. At least 16 characters |
| `MCPHUB_SECRET_KEY` | required | Encrypts upstream credentials. 64 hex characters |
| `MCPHUB_ADDR` | `127.0.0.1:8080` | Listen address |
| `MCPHUB_DB` | `mcphub.db` | SQLite file |
| `MCPHUB_CALL_TIMEOUT` | `1m` | Longest a tool call may take |
| `MCPHUB_HEALTH_INTERVAL` | `1m` | How often servers are checked and tools re-listed |
| `MCPHUB_LOG_RETENTION` | `720h` | How long call log entries are kept |

MCPHub speaks plain HTTP. Put a TLS reverse proxy in front before exposing it.

## Limits

- **HTTP servers only.** A stdio server would run as a process on the hub's machine, which needs
  the sandboxing below first.
- **Tools only.** Resources, prompts, sampling and elicitation are not passed through.
- **Static header credentials only,** one per server and shared by all agents. No OAuth.
- **One admin token,** with no admin roles and no log of admin changes.
- **One instance.** Rate limits are in memory and state is in SQLite.
- **It does not judge content.** A tool you approved can still return a prompt injection.
- **The first tool list is trusted.** Review it when you register a server.

## Roadmap

| Feature | |
| --- | --- |
| Register, search and connect to servers; list tools; API keys | done |
| Per-agent permissions, call log, health checks, rate limits | done |
| Import from the public MCP Registry | next |
| OAuth to upstream servers | next |
| Sandboxed stdio servers | later |
| Admin users, roles, SSO and an admin audit log; Postgres | later |

[docs/architecture.md](docs/architecture.md) explains the design, including where Python and Rust
would come in.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Report vulnerabilities privately, as described in
[SECURITY.md](SECURITY.md). To run the tests:

```bash
go test -race ./...
```

```bash
cd sdk/typescript && npm ci && npm run typecheck && npm test
```

Licensed under [Apache 2.0](LICENSE).
