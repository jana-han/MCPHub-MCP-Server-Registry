# Admin API

Send `Authorization: Bearer <token>`, with `MCPHUB_ADMIN_TOKEN` or a named admin's token. A viewer can
use every `GET` below except approvals, the registry, admins and changes. An approver can also use
the approvals requests. The rest need the admin role, and answer 403 without it. Bodies are JSON, and unknown fields are rejected.
Errors are `{"error": "message"}`. Response shapes are typed in
[`sdk/typescript/src/index.ts`](../sdk/typescript/src/index.ts).

| Request | |
| --- | --- |
| `GET /api/me` | Whose token this is, and its role |
| `GET /api/stats` | Totals, and the last 24 hours of calls |
| `GET /api/servers?q=` | Search by slug, name, description, tag or tool |
| `POST /api/servers` | Register: `slug`, `url`, and optionally `name`, `description`, `tags`, `auth: {header, value}` |
| `GET /api/servers/{slug}` | One server |
| `PATCH /api/servers/{slug}` | Change any field but `slug`; `enabled: false` stops all use; `auth: {}` removes the credential |
| `DELETE /api/servers/{slug}` | Delete, with its grants |
| `POST /api/servers/{slug}/sync` | Check health and list tools now |
| `POST /api/servers/{slug}/oauth` | Start an OAuth sign-in: `clientId` and `clientSecret` if the provider needs them. Returns the `url` to visit. Only the browser that sent this can finish it |
| `DELETE /api/servers/{slug}/oauth` | Forget the sign-in |
| `GET /api/registry?q=&cursor=` | Search the public registry by name, for servers the hub can use |
| `GET /api/tools?server=&q=` | Search tools; `state` is `approved`, `new` or `changed` |
| `POST /api/servers/{slug}/tools/{tool}/approve` | Approve the definition with this `hash`; 409 if it has changed |
| `PATCH /api/servers/{slug}/tools/{tool}` | `{"requiresApproval": true}` makes every call wait for a person; `false` stops that and clears its requests |
| `GET /api/approvals` | Unexpired requests: `pending` first, then `approved`, `rejected` and `used` |
| `POST /api/approvals/{id}/approve` | Let the agent make that call once; 409 if decided or expired |
| `POST /api/approvals/{id}/reject` | Refuse it, or take back an unused approval |
| `GET /api/agents`, `GET /api/agents/{name}` | Agents and their grants |
| `POST /api/agents` | Create: `name`, `ratePerMinute` (60). Returns `apiKey`, once |
| `POST /api/agents/{name}/rotate-key` | Replace the key at once |
| `DELETE /api/agents/{name}` | Delete; its key stops working |
| `PUT /api/agents/{name}/grants/{slug}` | Replace what it may call there: `{"tools": ["a", "b"]}`, `["*"]` or `[]` |
| `GET /api/calls?agent=&server=&status=&limit=&before=` | Call log, newest first; page with `before` set to the last `id` |
| `GET /api/admins` | Named admins |
| `POST /api/admins` | Create: `name`, and `role` (`viewer`, `approver` or `admin`). Returns `token`, once |
| `DELETE /api/admins/{name}` | Delete; the token stops working at once |
| `GET /api/changes?limit=&before=` | What admins changed, newest first |

Registering a server that is down succeeds, with `health: "unhealthy"` and `lastError` in the reply.
`GET /healthz` needs no token.

Call `status` is one of:

- `ok`
- `tool_error`: the server answered with an error
- `upstream_error`: it could not be reached, broke or timed out
- `denied`: the agent asked for a tool it cannot call
- `rate_limited`
- `approval_required`: the call is waiting for a person
- `rejected`: a person refused it

An approval's `arguments` is JSON text, not an object, because parsing it can round large numbers.
Show approvers the text.
