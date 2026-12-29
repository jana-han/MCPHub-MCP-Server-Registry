// The support desk from the README, without a model: register a server, give an
// agent part of it, and see what the agent can and cannot do.
//
//   cd sdk/typescript && npm ci && npx tsx ../../examples/support-agent.mts
import { connectAgent, McpHubAdmin } from "../sdk/typescript/src/index.js";

const baseUrl = process.env.MCPHUB_URL ?? "http://127.0.0.1:8080";
const token = process.env.MCPHUB_ADMIN_TOKEN;
if (!token) throw new Error("set MCPHUB_ADMIN_TOKEN");
const admin = new McpHubAdmin({ baseUrl, token });

const slug = "shop";
const name = `support-${Date.now()}`;
if (!(await admin.servers()).some((s) => s.slug === slug)) {
  await admin.registerServer({ slug, url: process.env.DEMO_URL ?? "http://127.0.0.1:9000/mcp", tags: ["support"] });
}
const { apiKey } = await admin.createAgent({ name });
await admin.setGrants(name, slug, ["lookup_customer"]);

// From here on, the code has only the agent's own key.
const agent = await connectAgent({ baseUrl, apiKey });
console.log("tools:   ", (await agent.listTools()).tools.map((t) => t.name));
const found = await agent.callTool({ name: "shop__lookup_customer", arguments: { email: "ada@example.com" } });
console.log("lookup:  ", found.content);
await agent
  .callTool({ name: "shop__refund_order", arguments: { orderId: "A-100", amount: 20 } })
  .then(() => console.log("refund:   allowed"), (e: Error) => console.log("refund:   blocked:", e.message));
await agent.close();

for (const c of await admin.calls({ agent: name })) console.log("log:     ", c.at, c.server, c.tool, c.status);
await admin.deleteAgent(name);
