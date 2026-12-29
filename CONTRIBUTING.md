# Contributing

Bug reports, fixes and ideas are welcome. For a new feature, open an issue first, so we can agree
on the approach before you write it. The [roadmap](README.md#roadmap) shows what is planned.

You need Go 1.26 or later:

```bash
gofmt -l . && go vet ./...
go test -race ./...
```

For the TypeScript SDK you also need Node.js 22. Its tests build and run the real hub:

```bash
cd sdk/typescript
npm ci
npm run typecheck
npm test
```

The dashboard tests drive a real browser:

```bash
cd dashboard/test
npm ci
npx playwright install chromium
npm test
```

[docs/architecture.md](docs/architecture.md) explains how the parts fit together.

- Access checks must fail closed. Add a test that shows the call did **not** reach the server.
- Never retry a tool call that may have run.
- Never log or return credentials, tool arguments or tool results.
- In the dashboard, insert data only as text. It comes from third-party servers.
- When you change the API, update `docs/api.md` and the SDK types too.
- Add a line to `CHANGELOG.md` for anything a user would notice.

Contributions are licensed under [Apache 2.0](LICENSE), like the rest of the project.
