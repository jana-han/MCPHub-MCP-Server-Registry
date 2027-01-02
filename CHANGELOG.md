# Changelog

## Unreleased

- OAuth: sign in to an upstream server from the dashboard. Tokens are encrypted and refreshed.
- Registry page: search the public MCP Registry and register a server from it.
- Named admins, each with a token and a role: viewer, approver or admin. `MCPHUB_ADMIN_TOKEN` still
  works, as the admin called root.
- A log of what admins changed, and who decided on each call.
- Webhook notifications when a call needs approval, a tool needs review or a server stops answering.
- New settings `MCPHUB_PUBLIC_URL`, `MCPHUB_WEBHOOK_URL` and `MCPHUB_REGISTRY_URL`. Set the first if
  you open the dashboard anywhere but `http://localhost:8080`.

## 0.2.0

- Human approval: mark a tool "Ask before each call", and each call waits for an admin to approve
  it, with its exact arguments, for one run. New Approvals page, API endpoints and SDK methods, and
  `MCPHUB_APPROVAL_TTL`. A 0.1.0 database is upgraded when the hub starts.
- Going back to 0.1.0 works, but it ignores approvals: marked tools run without asking.
- New call statuses `approval_required` and `rejected`.
- Deployment guide, a Python client example and a fuller README.
- Example and guide for guarding individual actions with LLM ToolCall.

## 0.1.0

First release:

- Register, search and check MCP servers, over streamable HTTP.
- One `/mcp` endpoint for agents, with an API key, tool grants and a rate limit for each agent.
- New and changed tool definitions are blocked until approved.
- Upstream credentials encrypted at rest.
- Call log, dashboard, admin API and TypeScript SDK.
- Binaries for Linux, macOS and Windows, and a Docker image for amd64 and arm64.
