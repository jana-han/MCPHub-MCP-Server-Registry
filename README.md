# MCPHub

**Open-source infrastructure for discovering, securing and operating MCP servers.**

[![CI](https://github.com/jana-han/MCPHub-MCP-Server-Registry/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/jana-han/MCPHub-MCP-Server-Registry/actions/workflows/ci.yml)
[![License](https://img.shields.io/badge/license-Apache_2.0-blue)](LICENSE)

MCP servers give AI agents their tools: search a database, send an email, refund an order. With a
few agents and a few servers, every agent ends up holding every server's address and credentials,
and nobody can say which agent may do what, or what it did.

MCPHub sits between them. Register each server once, then give each agent one URL and one key. The
agent sees only the tools you granted it. MCPHub adds the upstream credentials, enforces the limits
and logs every call.

![The MCPHub dashboard: three registered servers, one of them down, with totals for tools, agents, failed and blocked calls](docs/images/dashboard.png)

```text
 agents                         MCPHub                              MCP servers
┌──────────────┐   ┌──────────────────────────────────┐   ┌─────────────────────┐
│ support      │──▶│ /mcp   key ▶ rate ▶ grant ▶ call │──▶│ crm      (API key)  │
│ finance      │──▶│                                  │──▶│ payments (API key)  │
└──────────────┘   │ /api   servers, tools, agents,   │──▶│ calendar            │
 admins ──────────▶│ /      grants, log, health       │   └─────────────────────┘
                   └──────────────────────────────────┘
```

**Status:** early (0.2). It works and is tested end to end, but has not been run in production.

## What it does

| | |
| --- | --- |
| **Discover** | Search the public MCP Registry, and every server and tool you have registered |
| **Connect** | One MCP endpoint for all of them, for any MCP client in any language |
| **Authenticate** | A key for each agent; upstream API keys and OAuth sign-ins kept in the hub, encrypted |
| **Authorise** | Grant a whole server or single tools, for each agent |
| **Protect** | Rate limits, a review step for tools that appear or change, and human approval of calls to risky tools |
| **Observe** | A log of every call, refusal and admin change; health checks; webhook notifications |
| **Share the work** | Named admins who can view, approve calls, or change anything |

For example, a support agent needs customer records and nothing else. Grant it
`crm: lookup_customer`, and `refund_order` on the same server does not exist as far as it can tell.
If it asks anyway, the call is refused and logged. The finance agent gets both, on the same server,
with its own key and its own limit.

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
- **A person can hold the last key.** Mark a tool "Ask before each call" and nothing runs until an
  admin approves that call, with those exact arguments, once. The agent's code cannot skip it.
- **Revocation takes effect on the next request,** even in an open session.

## Try it

You need Docker, and a clone of this repository for the demo server.

```bash
export MCPHUB_ADMIN_TOKEN=$(openssl rand -hex 32) MCPHUB_SECRET_KEY=$(openssl rand -hex 32)
```

```bash
docker compose -f deployments/docker-compose.yml up --build -d
```

1. Open <http://localhost:8080> and sign in with the admin token (`echo $MCPHUB_ADMIN_TOKEN`).
2. Register the demo server: slug `shop`, URL `http://demo-server:9000/mcp`.
3. Under Agents, create an agent and copy its key.
4. Under Change access, grant it `lookup_customer` on `shop`.
5. [Connect a client](#connect-an-agent) with that key. It sees one tool, not two.

Keep both values: without the secret key, stored credentials cannot be read.

**Without the demo,** run the published image, with the same two variables set:

```bash
docker run -p 127.0.0.1:8080:8080 -v mcphub-data:/data \
  -e MCPHUB_ADMIN_TOKEN -e MCPHUB_SECRET_KEY ghcr.io/jana-han/mcphub:latest
```

**Without Docker,** download a binary from the
[releases page](https://github.com/jana-han/MCPHub-MCP-Server-Registry/releases), or use Go 1.26 or
later:

```bash
go run ./examples/demo-server &
go run ./cmd/mcphub
```

To run it for real, see [docs/deployment.md](docs/deployment.md).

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

Three runnable examples, for the demo server registered as `shop`:

- [`examples/agent.py`](examples/agent.py): Python, with the official MCP SDK and nothing of ours.
- [`examples/guarded_refunds.py`](examples/guarded_refunds.py): adds spending limits, human approval
  and no duplicate refunds, with LLM ToolCall. See
  [docs/guarding-actions.md](docs/guarding-actions.md).
- [`examples/support-agent.mts`](examples/support-agent.mts): TypeScript. Creates an agent, grants
  it one tool, and shows the other being blocked.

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
| `MCPHUB_APPROVAL_TTL` | `1h` | How long a call waits for approval, and how long an approval then lasts |
| `MCPHUB_PUBLIC_URL` | `http://localhost:8080` | Where admins open the dashboard. OAuth sign-ins return here, and notifications link here |
| `MCPHUB_WEBHOOK_URL` | none | Where to send [notifications](docs/deployment.md#notifications). Works with Slack |
| `MCPHUB_REGISTRY_URL` | the official registry | Another registry with the same API |
| `MCPHUB_HEALTH_INTERVAL` | `1m` | How often servers are checked and tools re-listed |
| `MCPHUB_LOG_RETENTION` | `720h` | How long call log entries are kept |

MCPHub speaks plain HTTP. Put a TLS reverse proxy in front before exposing it:
[docs/deployment.md](docs/deployment.md).

## Limits

- **HTTP servers only.** A stdio server would run as a process on the hub's machine, which needs
  the sandboxing below first.
- **Tools only.** Resources, prompts, sampling and elicitation are not passed through.
- **One credential or OAuth sign-in per server,** shared by all its agents. The server sees one user.
- **Admins sign in with a token.** There is no SSO, and roles cover the whole hub, not single servers.
- **One instance.** Rate limits are in memory and state is in SQLite.
- **It does not judge content.** A tool you approved can still return a prompt injection, and an agent can
  misuse a tool it was granted: see [docs/guarding-actions.md](docs/guarding-actions.md).
- **The first tool list is trusted.** Review it when you register a server, above all one you found in
  the registry: anyone can publish there.

## Roadmap

| Feature | |
| --- | --- |
| Register, search and connect to servers; list tools; API keys | done |
| Per-agent permissions, call log, health checks, rate limits | done |
| Human approval for risky tools | done |
| Search the public MCP Registry; OAuth to upstream servers | done |
| Named admins with roles, a log of their changes, webhook notifications | done |
| Sandboxed stdio servers | later |
| SSO for admins; an OAuth sign-in for each agent; Postgres | later |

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

```bash
cd dashboard/test && npm ci && npx playwright install chromium && npm test
```

Licensed under [Apache 2.0](LICENSE).

Maintained by [Janahan Thavendran](https://janahan.io).
