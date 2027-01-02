// Runs the SDK against the real hub and demo server, built with Go.
import assert from "node:assert/strict";
import { type ChildProcess, execFileSync, spawn } from "node:child_process";
import { mkdtempSync, rmSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, before, test } from "node:test";
import { connectAgent, McpHubAdmin, McpHubError } from "../src/index.js";

const root = join(import.meta.dirname, "../../..");
const dir = mkdtempSync(join(tmpdir(), "mcphub-"));
const token = "sdk-test-admin-token";
const children: ChildProcess[] = [];
let baseUrl: string;
let demoUrl: string;
let admin: McpHubAdmin;

function freePort(): Promise<number> {
  return new Promise((resolve) => {
    const s = createServer().listen(0, "127.0.0.1", () => {
      const { port } = s.address() as { port: number };
      s.close(() => resolve(port));
    });
  });
}

async function answers(url: string) {
  for (let i = 0; i < 100; i++) {
    if (await fetch(url).then(() => true, () => false)) return;
    await new Promise((r) => setTimeout(r, 50));
  }
  throw new Error(`${url} did not start`);
}

before(async () => {
  execFileSync("go", ["build", "-o", dir, "./cmd/mcphub", "./examples/demo-server"], { cwd: root, stdio: "inherit" });
  const start = (name: string, env: Record<string, string>) =>
    children.push(spawn(join(dir, name), { env: { ...process.env, ...env }, stdio: "inherit" }));
  const hub = `127.0.0.1:${await freePort()}`;
  const demo = `127.0.0.1:${await freePort()}`;
  start("demo-server", { DEMO_ADDR: demo, DEMO_TOKEN: "demo-token" });
  start("mcphub", {
    MCPHUB_ADDR: hub,
    MCPHUB_ADMIN_TOKEN: token,
    MCPHUB_SECRET_KEY: "ab".repeat(32),
    MCPHUB_DB: join(dir, "hub.db"),
  });
  baseUrl = `http://${hub}`;
  demoUrl = `http://${demo}/mcp`;
  await Promise.all([answers(`${baseUrl}/healthz`), answers(demoUrl)]);
  admin = new McpHubAdmin({ baseUrl: `${baseUrl}/`, token });
});

after(async () => {
  await Promise.all(
    children.map((c) => {
      const exited = new Promise((r) => c.once("exit", r));
      c.kill();
      return exited;
    }),
  );
  rmSync(dir, { recursive: true });
});

test("register, grant, call, audit, revoke", async () => {
  const server = await admin.registerServer({
    slug: "shop",
    url: demoUrl,
    tags: ["support"],
    auth: { header: "Authorization", value: "Bearer demo-token" },
  });
  assert.equal(server.health, "healthy", server.lastError);
  assert.equal(server.toolCount, 2);
  assert.deepEqual((await admin.servers("refund")).map((s) => s.slug), ["shop"]);

  const { apiKey } = await admin.createAgent({ name: "support-agent" });
  const agent = await admin.setGrants("support-agent", "shop", ["lookup_customer"]);
  assert.deepEqual(agent.grants, { shop: ["lookup_customer"] });

  const client = await connectAgent({ baseUrl, apiKey });
  assert.deepEqual((await client.listTools()).tools.map((t) => t.name), ["shop__lookup_customer"]);
  const result = await client.callTool({ name: "shop__lookup_customer", arguments: { email: "ada@example.com" } });
  assert.match(JSON.stringify(result.content), /Ada Example/);
  await assert.rejects(client.callTool({ name: "shop__refund_order", arguments: { orderId: "A-100", amount: 20 } }), /unknown tool/);

  assert.deepEqual((await admin.calls({ agent: "support-agent" })).map((c) => [c.tool, c.status]), [
    ["refund_order", "denied"],
    ["lookup_customer", "ok"],
  ]);
  const stats = await admin.stats();
  assert.equal(stats.calls24h, 2);
  assert.equal(stats.blocked24h, 1);

  await admin.setGrants("support-agent", "shop", ["refund_order"]);
  await admin.setRequiresApproval("shop", "refund_order", true);
  const refund = async () => {
    const res = await client.callTool({ name: "shop__refund_order", arguments: { orderId: "A-100", amount: 20 } });
    return JSON.stringify(res.content);
  };
  assert.match(await refund(), /waiting for it/);
  const [request] = await admin.approvals();
  assert.ok(request);
  assert.deepEqual([request.tool, request.status, JSON.parse(request.arguments)],
    ["refund_order", "pending", { orderId: "A-100", amount: 20 }]);
  await admin.approveCall(request.id);
  assert.match(await refund(), /Refunded £20.00/);
  assert.match(await refund(), /waiting for it/);
  const again = (await admin.approvals()).find((p) => p.status === "pending");
  await admin.rejectCall(again!.id);
  assert.match(await refund(), /rejected/);

  await admin.deleteAgent("support-agent");
  await assert.rejects(client.listTools());
  await client.close();
});

test("a named admin has a role, and changes are logged", async () => {
  const { token: key } = await admin.createAdmin({ name: "ada", role: "viewer" });
  const ada = new McpHubAdmin({ baseUrl, token: key });
  assert.equal((await ada.me()).role, "viewer");
  await ada.servers();
  await assert.rejects(ada.deleteServer("shop"), (e: McpHubError) => e.status === 403);
  assert.deepEqual((await admin.admins()).map((a) => a.name), ["ada"]);
  await admin.deleteAdmin("ada");
  await assert.rejects(ada.me(), (e: McpHubError) => e.status === 401);
  assert.deepEqual((await admin.changes({ limit: 1 })).map((c) => [c.admin, c.action, c.target]), [["root", "delete admin", "ada"]]);
});

test("errors carry the status and the hub's message", async () => {
  await assert.rejects(admin.server("no/such server"), (e: McpHubError) => e.status === 404 && e.message === "not found");
  await assert.rejects(new McpHubAdmin({ baseUrl, token: "wrong" }).stats(), (e: McpHubError) => e.status === 401);
});
