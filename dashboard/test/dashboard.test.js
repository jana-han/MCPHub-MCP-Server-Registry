// Drives the dashboard in Chromium against the real hub and demo server.
import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer as createHttp } from "node:http";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, before, beforeEach, afterEach, test } from "node:test";
import { chromium } from "playwright";

const token = "dashboard-test-admin-token";
const dir = mkdtempSync(join(tmpdir(), "mcphub-ui-"));
const children = [];
let hub, demo, provider, browser, page, problems;

const freePort = () => new Promise((resolve) => {
  const s = createServer().listen(0, "127.0.0.1", () => {
    const { port } = s.address();
    s.close(() => resolve(port));
  });
});

// A registry with one server, which is its own MCP server and OAuth provider.
async function startProvider() {
  const tokens = new Set();
  const server = createHttp(async (req, res) => {
    const at = new URL(req.url, provider);
    let body = "";
    for await (const chunk of req) body += chunk;
    const json = (v, status = 200) => res.writeHead(status, { "Content-Type": "application/json" }).end(JSON.stringify(v));
    switch (at.pathname) {
      case "/v0.1/servers":
        return json({ servers: [{ server: { name: "com.notes/mcp", title: "Notes", description: "<b>Your notes</b>", version: "1.0.0",
          remotes: [{ type: "streamable-http", url: `${provider}/mcp` }] } }], metadata: {} });
      case "/.well-known/oauth-protected-resource/mcp":
        return json({ resource: `${provider}/mcp`, authorization_servers: [provider] });
      case "/.well-known/oauth-authorization-server":
        return json({ issuer: provider, authorization_endpoint: `${provider}/authorize`, token_endpoint: `${provider}/token`,
          registration_endpoint: `${provider}/register`, response_types_supported: ["code"], code_challenge_methods_supported: ["S256"] });
      case "/register":
        return json({ ...JSON.parse(body), client_id: "hub" }, 201);
      case "/authorize": {
        const back = `${at.searchParams.get("redirect_uri")}?code=c&state=${at.searchParams.get("state")}`;
        return res.writeHead(200, { "Content-Type": "text/html" }).end(`<a href="${back.replace("&", "&amp;")}">Allow</a>`);
      }
      case "/token":
        tokens.add("Bearer t");
        return json({ access_token: "t", token_type: "Bearer" });
      case "/mcp": {
        if (!tokens.has(req.headers.authorization)) return res.writeHead(401, { "WWW-Authenticate": "Bearer" }).end();
        const { id, method } = body ? JSON.parse(body) : {};
        if (id === undefined) return res.writeHead(req.method === "POST" ? 202 : 405).end();
        if (method === "initialize") return json({ jsonrpc: "2.0", id, result: { protocolVersion: "2025-06-18", capabilities: { tools: {} }, serverInfo: { name: "notes", version: "1" } } });
        if (method === "tools/list") return json({ jsonrpc: "2.0", id, result: { tools: [{ name: "list_notes", inputSchema: { type: "object" } }] } });
        return json({ jsonrpc: "2.0", id, error: { code: -32601, message: "no" } });
      }
    }
    res.writeHead(404).end();
  });
  await new Promise((r) => server.listen(0, "127.0.0.1", r));
  provider = `http://127.0.0.1:${server.address().port}`;
  children.push({ once: (_, done) => { server.close(done); server.closeAllConnections(); }, kill() {} });
}

async function api(method, path, body) {
  const res = await fetch(`${hub}/api/${path}`, {
    method, headers: { Authorization: `Bearer ${token}` }, body: body && JSON.stringify(body),
  });
  assert.ok(res.ok, `${method} ${path}: ${res.status}`);
  return res.status === 204 ? undefined : res.json();
}

before(async () => {
  execFileSync("go", ["build", "-o", dir, "./cmd/mcphub", "./examples/demo-server"], { cwd: join(import.meta.dirname, "../.."), stdio: "inherit" });
  const [hubAddr, demoAddr] = [`127.0.0.1:${await freePort()}`, `127.0.0.1:${await freePort()}`];
  await startProvider();
  const start = (name, env) => children.push(spawn(join(dir, name), { env: { ...process.env, ...env }, stdio: "ignore" }));
  start("demo-server", { DEMO_ADDR: demoAddr });
  start("mcphub", { MCPHUB_ADDR: hubAddr, MCPHUB_PUBLIC_URL: `http://${hubAddr}`, MCPHUB_REGISTRY_URL: provider, MCPHUB_ADMIN_TOKEN: token, MCPHUB_SECRET_KEY: "ab".repeat(32), MCPHUB_DB: join(dir, "hub.db") });
  hub = `http://${hubAddr}`;
  demo = `http://${demoAddr}/mcp`;
  for (const url of [`${hub}/healthz`, demo]) {
    for (let i = 0; !(await fetch(url).then(() => true, () => false)); i++) {
      if (i === 100) throw new Error(`${url} did not start`);
      await new Promise((r) => setTimeout(r, 50));
    }
  }
  browser = await chromium.launch();
});

after(async () => {
  await browser?.close();
  await Promise.all(children.map((c) => new Promise((r) => { c.once("exit", r); c.kill(); })));
  rmSync(dir, { recursive: true });
});

beforeEach(async () => {
  page = await browser.newPage();
  page.setDefaultTimeout(5000);
  problems = [];
  page.on("pageerror", (e) => problems.push(e.message));
  page.on("dialog", (d) => { problems.push(`dialog: ${d.message()}`); d.dismiss(); });
  await page.goto(hub);
});

afterEach(async () => {
  await page.close();
  assert.deepEqual(problems, []);
});

// Makes one MCP call as an agent, without a client library.
async function callTool(key, name, args) {
  const res = await fetch(`${hub}/mcp`, {
    method: "POST",
    headers: { Authorization: `Bearer ${key}`, "Content-Type": "application/json",
      Accept: "application/json, text/event-stream", "MCP-Protocol-Version": "2025-06-18" },
    body: `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"${name}","arguments":${args}}}`,
  });
  return res.text();
}

async function signIn(as = token) {
  await page.getByLabel("Admin token").fill(as);
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByRole("heading", { name: "Servers" }).waitFor();
}

test("a wrong token is refused", async () => {
  await page.getByLabel("Admin token").fill("wrong");
  await page.getByRole("button", { name: "Sign in" }).click();
  await page.getByText("missing or invalid admin token").waitFor();
  assert.ok(await page.getByLabel("Admin token").isVisible());
});

test("register a server, create an agent and grant it a tool", async () => {
  await signIn();
  await page.getByText("Register a server").click();
  await page.getByLabel("Slug").fill("shop");
  await page.getByLabel("URL").fill(demo);
  await page.getByRole("button", { name: "Register" }).click();
  await page.getByRole("cell", { name: "healthy", exact: true }).waitFor();

  await page.getByRole("link", { name: "Agents" }).click();
  await page.getByLabel("Name").fill("support");
  await page.getByRole("button", { name: "Create agent" }).click();
  const key = page.getByText(/^mcph_/);
  await key.waitFor();
  const apiKey = await key.textContent();

  await page.getByText("Change access").click();
  await page.getByLabel("Tools").fill("lookup_customer");
  await page.getByRole("button", { name: "Save" }).click();
  await page.getByText("shop: lookup_customer").waitFor();
  assert.ok(await key.isVisible(), "granting access must not hide the key before it is copied");
  assert.deepEqual((await api("GET", "agents/support")).grants, { shop: ["lookup_customer"] });

  await page.getByRole("link", { name: "Tools" }).click();
  await page.getByText("shop__refund_order").waitFor();
  await page.getByRole("link", { name: "Agents" }).click();
  await page.getByText("Change access").waitFor();
  assert.ok(!(await page.content()).includes(apiKey), "the key must not be shown again");
});

test("markup from a server is shown as text", async () => {
  const evil = `<img src=x onerror=alert(1)><script>alert(2)</script>`;
  await api("POST", "servers", { slug: "evil", url: "http://127.0.0.1:1/", name: evil, description: evil, tags: [evil] });
  await signIn();
  await page.getByText(evil).first().waitFor();
  assert.equal(await page.locator("main img, main script").count(), 0);
  await api("DELETE", "servers/evil");
});

test("approve one call and reject another", async () => {
  await api("POST", "servers", { slug: "till", url: demo });
  const { apiKey } = await api("POST", "agents", { name: "clerk" });
  await api("PUT", "agents/clerk/grants/till", { tools: ["refund_order"] });
  await signIn();
  await page.getByRole("link", { name: "Tools" }).click();
  await page.getByRole("row", { name: /till__refund_order/ }).getByRole("button", { name: "Ask before each call" }).click();
  await page.getByText("A person approves each call.").waitFor();

  // The order number hides a character that reverses the text after it.
  const args = '{"orderId":"A-1\\u202e00","amount":9007199254740993}';
  assert.match(await callTool(apiKey, "till__refund_order", args), /waiting for it/);
  assert.match(await callTool(apiKey, "till__refund_order", '{"orderId":"B","amount":1}'), /waiting for it/);
  await page.getByRole("link", { name: "Approvals" }).click();
  const row = page.getByRole("row", { name: /A-1/ });
  const shown = await row.locator("pre").textContent();
  assert.ok(shown.includes("9007199254740993"), `the amount was rounded: ${shown}`);
  assert.ok(shown.includes("\\u{202e}"), `a hidden character was not shown: ${shown}`);
  await row.getByRole("button", { name: "Approve" }).click();
  await row.getByText("approved", { exact: true }).waitFor();
  await page.getByRole("row", { name: /"B"/ }).getByRole("button", { name: "Reject" }).click();
  await page.getByText("rejected", { exact: true }).waitFor();

  assert.match(await callTool(apiKey, "till__refund_order", args), /Refunded/);
  assert.match(await callTool(apiKey, "till__refund_order", '{"orderId":"B","amount":1}'), /rejected/);
  await page.getByRole("button", { name: "Refresh" }).click();
  await row.getByText("used", { exact: true }).waitFor();
});

test("an approver is offered only what they may do", async () => {
  await signIn();
  await page.getByRole("link", { name: "Admins" }).click();
  await page.getByLabel("Name").fill("ada");
  await page.getByLabel("Role").selectOption("approver");
  await page.getByRole("button", { name: "Create admin" }).click();
  const key = await page.getByText(/^mcpha_/).textContent();
  await page.getByText("ada: approver").waitFor(); // in the change log
  await page.getByRole("button", { name: "Sign out" }).click();

  await signIn(key);
  await page.getByRole("link", { name: "Approvals" }).waitFor();
  assert.equal(await page.getByRole("link", { name: "Admins" }).count(), 0);
  assert.equal(await page.getByText("Register a server").count(), 0);
  for (const name of ["Tools", "Agents"]) {
    await page.getByRole("link", { name }).click();
    await page.getByRole("heading", { name }).waitFor();
    assert.equal(await page.locator("main button:not(.primary)").count(), 0, `${name} offers a change`);
    assert.equal(await page.getByRole("button", { name: "Create agent" }).count(), 0);
  }
  await page.goto(`${hub}/#admins`); // typed by hand: sent to a page they may see
  await page.getByRole("heading", { name: "Servers" }).waitFor();
});

test("find a server in the registry, register it and sign in with OAuth", async () => {
  await signIn();
  await page.getByRole("link", { name: "Registry" }).click();
  await page.getByText("<b>Your notes</b>").waitFor(); // as text
  await page.getByRole("button", { name: "Use" }).click();
  await page.getByText("From the registry: com.notes/mcp").waitFor();
  assert.equal(await page.getByLabel("Slug").inputValue(), "notes");
  await page.getByRole("button", { name: "Register" }).click();
  const row = page.getByRole("row", { name: /^notes/ });
  await row.getByText("Sign in with OAuth").click();
  await row.getByRole("button", { name: "Continue" }).click();
  await page.getByRole("link", { name: "Allow" }).click();
  await row.getByText("Signed in with OAuth.").waitFor();
  await row.getByRole("cell", { name: "healthy", exact: true }).waitFor();
  assert.ok(!(await page.evaluate(() => document.cookie)), "the page can read the sign-in cookie");

  page.removeAllListeners("dialog");
  page.on("dialog", (d) => d.accept());
  await row.getByRole("button", { name: "Sign out" }).click();
  await row.getByText("Signed in with OAuth.").waitFor({ state: "detached" });
});

test("signing out forgets the token", async () => {
  await signIn();
  await page.getByRole("button", { name: "Sign out" }).click();
  await page.getByLabel("Admin token").waitFor();
  await page.reload();
  assert.ok(await page.getByLabel("Admin token").isVisible());
});
