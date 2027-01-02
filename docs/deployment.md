# Deployment

MCPHub is one process and one SQLite file. Run a single instance: rate limits are kept in memory.

## Before you expose it

1. **Generate both secrets** with `openssl rand -hex 32` and keep them in a secret manager. Anyone
   with the admin token controls every server and grant.
2. **Put TLS in front.** MCPHub speaks plain HTTP, and keys travel in headers.
3. **Expose only `/mcp`.** Agents need nothing else. Keep `/` and `/api/` on a private network or
   VPN, as there is no lockout after wrong guesses. `/oauth/callback` belongs with them: only an
   admin's browser opens it.
4. **Give each person their own token,** under Admins, with the least role they need. Keep
   `MCPHUB_ADMIN_TOKEN` for emergencies.
5. **Set `MCPHUB_PUBLIC_URL`** to the address admins open, such as `https://mcphub.internal.example`.
6. **Use HTTPS upstream** for any server that needs a credential and is not on a private network.

With [Caddy](https://caddyserver.com), which obtains the certificate itself:

```text
mcp.example.com {
	handle /mcp {
		reverse_proxy 127.0.0.1:8080
	}
	respond 404
}
```

Other proxies need two settings: do not buffer responses, which may be event streams, and allow
requests to last at least as long as `MCPHUB_CALL_TIMEOUT`.

## Watch it

- `GET /healthz` answers `ok` while the process is up. It does not depend on upstream servers.
- `GET /api/stats` has the totals to alert on, such as `toolsNeedReview` and `failed24h`.
- `callsToApprove` in the same reply is how many calls are waiting for a person.
- Problems with upstream servers are written to standard error.

## Notifications

Set `MCPHUB_WEBHOOK_URL`, and the hub posts JSON there when something needs a person:

| `event` | |
| --- | --- |
| `approval.requested` | An agent's call is waiting. Sent once for each request |
| `tools.to_review` | A server has new or changed tools, which are blocked |
| `server.unhealthy` | A server that was working has stopped answering |

`text` is a sentence with a link to the dashboard, so a Slack incoming webhook works as it is. The
other fields are `url`, `server`, `tool`, `agent` and `approvalId`. A call's arguments are never
included. A failed delivery is tried three times, then logged and dropped, so keep an eye on
`callsToApprove` too. Messages still waiting when the hub stops are lost.

## Back up

Stop the hub, then copy the database file. While it is running, recent changes may be only in the
`-wal` file next to it. With Docker, for a volume called `mcphub-data`:

```bash
docker run --rm -v mcphub-data:/data:ro -v "$PWD":/backup alpine cp -r /data /backup/mcphub-backup
```

Back up `MCPHUB_SECRET_KEY` separately. Agent keys and grants work without it, but upstream
credentials are lost.

## Upgrade

Read the [changelog](../CHANGELOG.md), back up, and start the new version on the same database. Pin
a version such as `ghcr.io/jana-han/mcphub:0.2.0` rather than `latest`.

## If something leaks

| Leaked | Do this |
| --- | --- |
| An agent's key | `POST /api/agents/{name}/rotate-key`, or New key in the dashboard. The old key stops at once |
| An upstream credential | Replace it at the provider, then `PATCH /api/servers/{slug}` with the new `auth` |
| An admin's token | Delete that admin and create them again. Check Changes for what was done with it |
| An OAuth sign-in | Revoke the hub's access at the provider, then sign in again |
| `MCPHUB_ADMIN_TOKEN` | Restart with a new `MCPHUB_ADMIN_TOKEN`, then review servers, grants, admins and tool approvals |
| The secret key and the database | Replace every upstream credential, then restart with a new key and enter them again |

Then check the call log for what was done with it.
