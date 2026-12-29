# Architecture

One Go binary with two parts that share only the store and the upstream session pool:

| Part | Package | Serves | Used by |
| --- | --- | --- | --- |
| Control plane | `internal/api` | `/api/`, and the dashboard at `/` | Admins |
| Data plane | `internal/gateway` | `/mcp` | Agents |
| Upstream sessions, sync, health | `internal/upstream` | | Both |
| State | `internal/store` | | Both |

They are separate packages, not separate services: a network hop between them would add failure
modes and nothing else at this size. The gateway keeps no MCP sessions with agents, so splitting it
out later means moving the store to Postgres and the rate limits to shared storage.

## A tool call

1. The API key identifies the agent. Only its SHA-256 is stored; the key is 256 random bits.
2. The gateway loads the agent's permitted tools: granted, approved, and on an enabled server. This
   is read on every request, which is why a revocation needs no propagation.
3. The rate limit applies, including to calls that will be denied.
4. A tool outside the list gets "unknown tool", whether or not it exists.
5. The call goes out on a session belonging to this agent and this server alone, because a server
   may keep state in it. The credential is added at the HTTP layer.
6. The outcome is logged. Arguments and results are not, as they often hold personal data.

A failed call is never repeated once it may have reached the tool. The one automatic retry is for a
session the server no longer knows, which the protocol has it reject before running anything.

## Tool approval

Each sync hashes every tool's name, description, schemas and annotations. The first list is
approved, since an admin has just added the server. After that a tool is callable only while its
current hash is the approved one. Agents are always shown the approved definition from the store,
never a live one, so a change made between syncs does not reach them.

This covers what a server *says* about a tool. A server can still change what the tool *does*
without changing its definition, and MCPHub cannot see that.

## Languages

Go for the hub, and TypeScript for the SDK. The dashboard is plain JavaScript, embedded in the
binary with no build step. Two more were considered and left out until something needs them:

- **Python**, for agent integrations. MCP is already the integration: a LangGraph agent, or any
  other with an MCP client, connects to `/mcp` as it is. An evaluation suite would be a reason.
- **Rust**, for isolation. Rust does not sandbox a process; containers, WASM or the OS do. It
  becomes worth choosing when stdio servers are run inside a WASM runtime.
