# Deployment

MCPHub is one process and one SQLite file. Run a single instance: rate limits are kept in memory.

## Before you expose it

1. **Generate both secrets** with `openssl rand -hex 32` and keep them in a secret manager. Anyone
   with the admin token controls every server and grant.
2. **Put TLS in front.** MCPHub speaks plain HTTP, and keys travel in headers.
3. **Expose only `/mcp`.** Agents need nothing else. Keep `/` and `/api/` on a private network or
   VPN, as there is one shared admin token and no lockout after wrong guesses.
4. **Use HTTPS upstream** for any server that needs a credential and is not on a private network.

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
- `callsToApprove` in the same reply is how many calls are waiting for a person. The hub sends no
  notifications, so poll this if approvals are urgent.
- Problems with upstream servers are written to standard error.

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
a version such as `ghcr.io/jana-han/mcphub:0.1.0` rather than `latest`.

## If something leaks

| Leaked | Do this |
| --- | --- |
| An agent's key | `POST /api/agents/{name}/rotate-key`, or New key in the dashboard. The old key stops at once |
| An upstream credential | Replace it at the provider, then `PATCH /api/servers/{slug}` with the new `auth` |
| The admin token | Restart with a new `MCPHUB_ADMIN_TOKEN`, then review servers, grants and tool approvals |
| The secret key and the database | Replace every upstream credential, then restart with a new key and enter them again |

Then check the call log for what was done with it.
