import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StreamableHTTPClientTransport } from "@modelcontextprotocol/sdk/client/streamableHttp.js";

export interface Server {
  slug: string;
  name: string;
  description: string;
  url: string;
  tags: string[];
  /** Name of the credential header sent upstream. The value is never returned. */
  authHeader?: string;
  enabled: boolean;
  /** The hub is signed in with OAuth, which is done in the dashboard. */
  oauth: boolean;
  health: "unknown" | "healthy" | "unhealthy";
  lastError?: string;
  lastCheckedAt?: string;
  latencyMs: number;
  /** Fraction of health checks that passed, 0 to 1. */
  availability: number;
  toolCount: number;
  /** Tools that are blocked until approved. */
  reviewCount: number;
  createdAt: string;
  /** After a registration or sync: tools the hub cannot offer, and why. */
  skippedTools?: string[];
}

export interface ServerInput {
  slug: string;
  url: string;
  name?: string;
  description?: string;
  tags?: string[];
  auth?: { header: string; value: string };
}

/** A server in a public registry, as its publisher describes it. */
export interface Listing {
  name: string;
  title?: string;
  description: string;
  version: string;
  website?: string;
  repository?: string;
  /** May have {placeholders} to fill in. */
  url: string;
  headers?: { name: string; description?: string; required: boolean }[];
}

export type ServerUpdate = Partial<Omit<ServerInput, "slug">> & { enabled?: boolean };

export interface Tool {
  server: string;
  name: string;
  description: string;
  /** The MCP tool definition, as the server lists it now. */
  definition: { name: string; inputSchema: unknown; [key: string]: unknown };
  hash: string;
  state: "approved" | "new" | "changed";
  /** A person must approve every call. */
  requiresApproval: boolean;
}

export interface Agent {
  name: string;
  ratePerMinute: number;
  createdAt: string;
  /** Server slug to allowed tools; ["*"] is every approved tool. */
  grants: Record<string, string[]>;
}

export type CallStatus = "ok" | "tool_error" | "upstream_error" | "denied" | "rate_limited" | "approval_required" | "rejected";

/** One call to a tool that requires approval. */
export interface Approval {
  id: number;
  agent: string;
  server: string;
  tool: string;
  /** The exact JSON text that will be sent. Parsing it can round large numbers. */
  arguments: string;
  /** "approved" lets the agent make the call once; it is then "used". */
  status: "pending" | "approved" | "rejected" | "used";
  /** The admin who decided. */
  decidedBy?: string;
  createdAt: string;
  expiresAt: string;
}

export interface Call {
  id: number;
  at: string;
  agent: string;
  server: string;
  tool: string;
  status: CallStatus;
  latencyMs: number;
  error?: string;
}

/** Each role includes the ones before it. */
export type Role = "viewer" | "approver" | "admin";

export interface Admin {
  name: string;
  role: Role;
  createdAt: string;
}

/** One thing an admin did. */
export interface Change {
  id: number;
  at: string;
  admin: string;
  action: string;
  target: string;
}

export interface Stats {
  servers: number;
  healthyServers: number;
  tools: number;
  toolsNeedReview: number;
  agents: number;
  calls24h: number;
  failed24h: number;
  blocked24h: number;
  callsToApprove: number;
  p95LatencyMs24h: number;
}

export class McpHubError extends Error {
  override name = "McpHubError";
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

/** Client for the admin API. It holds the admin token: never ship it to an agent. */
export class McpHubAdmin {
  readonly #baseUrl: string;
  readonly #token: string;

  constructor(options: { baseUrl: string; token: string }) {
    this.#baseUrl = options.baseUrl.replace(/\/+$/, "");
    this.#token = options.token;
  }

  stats(): Promise<Stats> {
    return this.#request("GET", "stats");
  }

  /** Search servers by name, description, tag or the tools they offer. */
  servers(query = ""): Promise<Server[]> {
    return this.#request("GET", `servers${search({ q: query })}`);
  }
  server(slug: string): Promise<Server> {
    return this.#request("GET", path`servers/${slug}`);
  }
  /** Register a server and list its tools. Check `health` on the result. */
  registerServer(input: ServerInput): Promise<Server> {
    return this.#request("POST", "servers", input);
  }
  updateServer(slug: string, update: ServerUpdate): Promise<Server> {
    return this.#request("PATCH", path`servers/${slug}`, update);
  }
  deleteServer(slug: string): Promise<void> {
    return this.#request("DELETE", path`servers/${slug}`);
  }
  syncServer(slug: string): Promise<Server> {
    return this.#request("POST", path`servers/${slug}/sync`);
  }

  /** Forget the OAuth sign-in to a server. */
  signOutServer(slug: string): Promise<void> {
    return this.#request("DELETE", path`servers/${slug}/oauth`);
  }
  /** Search the public registry by name. A page can be empty and still have a `next`. */
  searchRegistry(filter: { q?: string; cursor?: string } = {}): Promise<{ servers: Listing[]; next?: string }> {
    return this.#request("GET", `registry${search(filter)}`);
  }

  tools(filter: { server?: string; q?: string } = {}): Promise<Tool[]> {
    return this.#request("GET", `tools${search(filter)}`);
  }
  /** Approve the definition you hold. Fails with 409 if it has changed since. */
  approveTool(tool: Pick<Tool, "server" | "name" | "hash">): Promise<void> {
    return this.#request("POST", path`servers/${tool.server}/tools/${tool.name}/approve`, { hash: tool.hash });
  }

  /** Make every call to a tool wait for a person, or stop doing so. */
  setRequiresApproval(server: string, tool: string, requiresApproval: boolean): Promise<void> {
    return this.#request("PATCH", path`servers/${server}/tools/${tool}`, { requiresApproval });
  }
  /** Calls waiting for a decision, then recent decisions. */
  approvals(): Promise<Approval[]> {
    return this.#request("GET", "approvals");
  }
  /** Let the agent make this call once. */
  approveCall(id: number): Promise<void> {
    return this.#request("POST", path`approvals/${String(id)}/approve`);
  }
  /** Refuse a call, or take back an approval that has not been used. */
  rejectCall(id: number): Promise<void> {
    return this.#request("POST", path`approvals/${String(id)}/reject`);
  }

  agents(): Promise<Agent[]> {
    return this.#request("GET", "agents");
  }
  /** The API key is returned once and cannot be read again. */
  createAgent(input: { name: string; ratePerMinute?: number }): Promise<Agent & { apiKey: string }> {
    return this.#request("POST", "agents", input);
  }
  rotateAgentKey(name: string): Promise<Agent & { apiKey: string }> {
    return this.#request("POST", path`agents/${name}/rotate-key`);
  }
  deleteAgent(name: string): Promise<void> {
    return this.#request("DELETE", path`agents/${name}`);
  }
  /** Replace what an agent may call on a server: ["*"] for all, [] for none. */
  setGrants(agent: string, server: string, tools: string[]): Promise<Agent> {
    return this.#request("PUT", path`agents/${agent}/grants/${server}`, { tools });
  }

  /** Who this token belongs to. */
  me(): Promise<Admin> {
    return this.#request("GET", "me");
  }
  admins(): Promise<Admin[]> {
    return this.#request("GET", "admins");
  }
  /** The token is returned once and cannot be read again. */
  createAdmin(input: { name: string; role: Role }): Promise<{ name: string; role: Role; token: string }> {
    return this.#request("POST", "admins", input);
  }
  deleteAdmin(name: string): Promise<void> {
    return this.#request("DELETE", path`admins/${name}`);
  }
  /** What admins did, newest first. Pass the last id as `before` for the next page. */
  changes(filter: { limit?: number; before?: number } = {}): Promise<Change[]> {
    return this.#request("GET", `changes${search(filter)}`);
  }

  /** The call log, newest first. Pass the last id as `before` for the next page. */
  calls(
    filter: { agent?: string; server?: string; status?: CallStatus; limit?: number; before?: number } = {},
  ): Promise<Call[]> {
    return this.#request("GET", `calls${search(filter)}`);
  }

  async #request<T>(method: string, route: string, body?: unknown): Promise<T> {
    const res = await fetch(`${this.#baseUrl}/api/${route}`, {
      method,
      headers: {
        Authorization: `Bearer ${this.#token}`,
        ...(body === undefined ? {} : { "Content-Type": "application/json" }),
      },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
    const text = await res.text();
    if (!res.ok) {
      let message = text || res.statusText;
      try {
        message = JSON.parse(text).error ?? message;
      } catch {
        // Not from the hub: a proxy's error page, say.
      }
      throw new McpHubError(res.status, message);
    }
    return (text ? JSON.parse(text) : undefined) as T;
  }
}

/**
 * Connect an agent. The result is a standard MCP client, so it works with any
 * framework that accepts one. It lists only the tools this agent may call, named
 * `<server>__<tool>`.
 */
export async function connectAgent(options: { baseUrl: string; apiKey: string; name?: string }): Promise<Client> {
  const client = new Client({ name: options.name ?? "mcphub-agent", version: "0.2.0" });
  await client.connect(
    new StreamableHTTPClientTransport(new URL(`${options.baseUrl.replace(/\/+$/, "")}/mcp`), {
      requestInit: { headers: { Authorization: `Bearer ${options.apiKey}` } },
    }),
  );
  return client;
}

function path(parts: TemplateStringsArray, ...values: string[]): string {
  return String.raw({ raw: parts }, ...values.map(encodeURIComponent));
}

function search(params: Record<string, string | number | undefined>): string {
  const q = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v !== undefined && v !== "") q.set(k, String(v));
  return q.size ? `?${q}` : "";
}
