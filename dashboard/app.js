// The dashboard. Server names, tool descriptions and log entries come from third
// parties, so everything is inserted as text: el() has no way to add HTML.

const $ = (id) => document.getElementById(id);
const TOKEN = "mcphub-admin-token"; // sessionStorage: gone when the tab closes

function el(tag, props = {}, ...children) {
  const node = document.createElement(tag);
  for (const [k, v] of Object.entries(props)) {
    if (k in node) node[k] = v;
    else node.setAttribute(k, v);
  }
  node.append(...children.flat().filter((c) => c != null));
  return node;
}

async function api(method, path, body) {
  const res = await fetch(`/api/${path}`, {
    method,
    headers: { Authorization: `Bearer ${sessionStorage.getItem(TOKEN)}` },
    body: body && JSON.stringify(body),
  });
  if (res.status === 204) return;
  const data = await res.json().catch(() => ({ error: `HTTP ${res.status}` }));
  if (res.status === 401) {
    sessionStorage.removeItem(TOKEN);
    me = null;
    render();
  }
  if (!res.ok) throw new Error(data.error);
  return data;
}

let noticeTimer;
function notify(err) {
  $("notice").textContent = err.message;
  $("notice").hidden = false;
  clearTimeout(noticeTimer);
  noticeTimer = setTimeout(() => ($("notice").hidden = true), 8000);
}

// visible spells out characters that could disguise what an approver is reading,
// such as the ones that reverse text or take up no space.
const visible = (text) => text.replace(/[^\P{C}\n]|[\u2028\u2029\u115f\u1160\u3164\uffa0]/gu,
  (c) => `\\u{${c.codePointAt(0).toString(16)}}`);

// What the signed-in admin may do. The hub enforces it; this only decides what
// is worth showing.
let me = null;
const roles = ["viewer", "approver", "admin"];
const can = (role) => roles.indexOf(me?.role) >= roles.indexOf(role);
const ifAdmin = (...parts) => (can("admin") ? parts : []);

const enc = encodeURIComponent;
const when = (iso) => (iso ? new Date(iso).toLocaleString() : "never");

// button runs an action, then redraws the page.
function button(label, action, confirmText) {
  const b = el("button", { type: "button" }, label);
  b.onclick = async () => {
    if (confirmText && !confirm(confirmText)) return;
    b.disabled = true;
    try {
      await action();
      await render();
    } catch (err) {
      notify(err);
    } finally {
      b.disabled = false;
    }
  };
  return b;
}

function field(label, props) {
  return el("label", {}, label, el("input", props));
}

// form calls submit with the named fields, leaving out blank ones.
function form(fields, submitLabel, submit) {
  const f = el("form", {}, fields, el("button", { className: "primary" }, submitLabel));
  f.onsubmit = async (e) => {
    e.preventDefault();
    const b = f.querySelector("button");
    b.disabled = true;
    try {
      await submit(Object.fromEntries([...new FormData(f)].filter(([, v]) => v !== "")));
    } catch (err) {
      notify(err);
    } finally {
      b.disabled = false;
    }
  };
  return f;
}

function table(headings, rows, empty) {
  if (!rows.length) return el("div", { className: "scroll" }, el("p", { className: "empty" }, empty));
  return el("div", { className: "scroll" }, el("table", {},
    el("thead", {}, el("tr", {}, headings.map((h) => el("th", {}, h)))),
    el("tbody", {}, rows.map((cells) => el("tr", {}, cells.map((c) => (c instanceof HTMLTableCellElement ? c : el("td", {}, c))))))));
}
const num = (v) => el("td", { className: "num" }, String(v));
const note = (text) => (text ? el("p", {}, text) : null);

const query = {}; // search text per page, kept across redraws

function searchForm(page, placeholder) {
  return form([field("Search", { name: "q", type: "search", placeholder, value: query[page] ?? "" })], "Search",
    ({ q }) => { query[page] = q ?? ""; return render(); });
}

// signInForm sends the admin to the server's OAuth provider, which sends them
// back to the servers page.
function signInForm(s) {
  return el("details", {}, el("summary", {}, s.oauth ? "Sign in again" : "Sign in with OAuth"), form([
    field("Client ID, only if the provider needs one", { name: "clientId", autocomplete: "off" }),
    field("Client secret", { name: "clientSecret", type: "password", autocomplete: "off" }),
  ], "Continue", async (client) => {
    const { url } = await api("POST", `servers/${enc(s.slug)}/oauth`, client);
    if (!/^https?:/.test(url)) throw new Error("The provider's address is not a web page.");
    location.href = url;
  }));
}

// slugFrom suggests one from a registry name such as com.example/mcp.
function slugFrom(name) {
  const [space, id] = name.split("/");
  const word = /^(mcp|server|mcp-server)$/i.test(id ?? "") ? space.split(".").pop() : id ?? space;
  return word.toLowerCase().replace(/[^a-z0-9]+/g, "-").slice(0, 32).replace(/^-|-$/g, "");
}

const pages = {
  async servers() {
    const [stats, servers] = await Promise.all([api("GET", "stats"), api("GET", `servers?q=${enc(query.servers ?? "")}`)]);
    const stat = (label, value) => el("div", {}, el("dt", {}, label), el("dd", {}, String(value)));
    const health = (s) => !s.enabled ? "disabled"
      : el("span", { className: { healthy: "good", unhealthy: "bad" }[s.health] ?? "" }, s.health);
    return [
      el("dl", { className: "stats" },
        stat("servers healthy", `${stats.healthyServers} / ${stats.servers}`),
        stat("tools", stats.tools),
        stat("tools to review", stats.toolsNeedReview),
        stat("calls to approve", stats.callsToApprove),
        stat("agents", stats.agents),
        stat("calls, 24 h", stats.calls24h),
        stat("failed, 24 h", stats.failed24h),
        stat("blocked, 24 h", stats.blocked24h),
        stat("p95 latency, 24 h", `${stats.p95LatencyMs24h} ms`)),
      el("h2", {}, "Servers"),
      ifAdmin(el("details", { open: draft !== null }, el("summary", {}, "Register a server"),
        draft && el("p", {}, `From the registry: ${draft.name}. `, ...(draft.headers ?? []).map((h) => `It ${h.required ? "needs" : "accepts"} the header ${h.name}${h.description ? `: ${h.description}` : ""}. `)), form([
        field("Slug", { name: "slug", required: true, value: draft ? slugFrom(draft.name) : "", placeholder: "crm", pattern: "[a-z0-9]([a-z0-9\\-]{0,30}[a-z0-9])?", title: "Lowercase letters, digits and hyphens" }),
        field("URL", { name: "url", type: "text", inputMode: "url", required: true, value: draft?.url ?? "", placeholder: "https://crm.example.com/mcp" }),
        field("Description", { name: "description", value: draft?.description ?? "" }),
        field("Tags, comma separated", { name: "tags" }),
        field("Credential header", { name: "header", value: draft?.headers?.[0]?.name ?? "", placeholder: "Authorization" }),
        field("Credential value", { name: "value", type: "password", autocomplete: "off", placeholder: "Bearer …" }),
      ], "Register", async ({ tags, header, value, ...server }) => {
        if (tags) server.tags = tags.split(",").map((t) => t.trim()).filter(Boolean);
        if (header || value) server.auth = { header: header ?? "", value: value ?? "" };
        const created = await api("POST", "servers", server);
        draft = null;
        await render();
        if (created.health !== "healthy") notify(new Error(`Registered, but unreachable: ${created.lastError}`));
        else if (created.skippedTools) notify(new Error(`Skipped tools: ${created.skippedTools.join("; ")}`));
      }))),
      searchForm("servers", "name, tag or tool"),
      table(["Server", "Health", "Availability", "Latency", "Tools", "Checked", ""], servers.map((s) => [
        el("td", {}, el("strong", {}, s.slug), s.tags.length ? ` ${s.tags.join(", ")}` : "", note(s.description), note(s.url), note(s.oauth && "Signed in with OAuth.")),
        el("td", {}, health(s), s.enabled ? note(s.lastError) : null,
          can("admin") && s.enabled && !s.authHeader && s.health !== "healthy" ? signInForm(s) : null),
        num(s.lastCheckedAt ? `${(s.availability * 100).toFixed(1)}%` : "–"),
        num(s.lastCheckedAt ? `${s.latencyMs} ms` : "–"),
        el("td", { className: "num" }, String(s.toolCount), s.reviewCount ? el("p", {}, `${s.reviewCount} to review`) : null),
        when(s.lastCheckedAt),
        el("div", { className: "actions" }, ifAdmin(
          button("Sync", () => api("POST", `servers/${enc(s.slug)}/sync`)),
          s.oauth ? button("Sign out", () => api("DELETE", `servers/${enc(s.slug)}/oauth`), `Sign out of ${s.slug}? Agents cannot use it until you sign in again.`) : null,
          button(s.enabled ? "Disable" : "Enable", () => api("PATCH", `servers/${enc(s.slug)}`, { enabled: !s.enabled })),
          button("Delete", () => api("DELETE", `servers/${enc(s.slug)}`), `Delete ${s.slug} and every grant to it?`))),
      ]), query.servers ? "Nothing matches." : "No servers yet. Register one above."),
    ];
  },

  async registry() {
    const { q = "", cursor = "" } = query.registry ?? {};
    const found = await api("GET", `registry?q=${enc(q)}&cursor=${enc(cursor)}`);
    const link = (href, label) => (href ? el("a", { href, target: "_blank", rel: "noreferrer" }, label) : null);
    return [
      el("h2", {}, "Registry"),
      el("p", {}, "Servers that others have published. Being listed does not make a server safe: check who runs it before you register it."),
      form([field("Search by name", { name: "q", type: "search", value: q })], "Search", (input) => { query.registry = { q: input.q }; return render(); }),
      table(["Server", "Address", "Links", ""], found.servers.map((s) => [
        el("td", {}, el("strong", {}, s.title || s.name), ` ${s.version}`, note(s.name), note(s.description)),
        el("td", {}, note(s.url), note((s.headers ?? []).some((h) => h.required) && "Needs a credential.")),
        el("div", { className: "actions" }, [link(s.website, "Website"), link(s.repository, "Source")].filter(Boolean)),
        el("button", { type: "button", onclick: () => { draft = s; location.hash = "servers"; } }, "Use"),
      ]), found.next ? "Nothing on this page that the hub can use. Try the next one." : "Nothing found that the hub can use."),
      found.next && el("p", {}, button("Next page", () => { query.registry = { q, cursor: found.next }; })),
    ];
  },

  async tools() {
    const tools = await api("GET", `tools?q=${enc(query.tools ?? "")}`);
    tools.sort((a, b) => (a.state === "approved") - (b.state === "approved")); // reviews first
    return [
      el("h2", {}, "Tools"),
      searchForm("tools", "name or description"),
      table(["Tool", "State", "Definition", ""], tools.map((t) => [
        el("td", {}, el("strong", {}, `${t.server}__${t.name}`), note(t.description), note(t.requiresApproval && "A person approves each call.")),
        el("span", { className: t.state === "approved" ? "good" : "warn" }, t.state),
        el("details", { open: t.state !== "approved" }, el("summary", {}, "JSON"), el("pre", {}, JSON.stringify(t.definition, null, 2))),
        el("div", { className: "actions" }, ifAdmin(
          t.state === "approved" ? null : button("Approve", () => api("POST", `servers/${enc(t.server)}/tools/${enc(t.name)}/approve`, { hash: t.hash })),
          button(t.requiresApproval ? "Stop asking" : "Ask before each call",
            () => api("PATCH", `servers/${enc(t.server)}/tools/${enc(t.name)}`, { requiresApproval: !t.requiresApproval }),
            t.requiresApproval ? `Let agents call ${t.server}__${t.name} without asking a person?` : undefined))),
      ]), query.tools ? "Nothing matches." : "No tools yet. Register a server first."),
    ];
  },

  async agents() {
    const [agents, servers] = await Promise.all([api("GET", "agents"), api("GET", "servers")]);
    const showKey = (a) => { freshKey = a; };
    const key = freshKey;
    return [
      el("h2", {}, "Agents"),
      key && el("div", { className: "key" }, `API key for ${key.name}. Copy it now, it is not shown again: `, el("code", {}, key.apiKey)),
      ifAdmin(form([
        field("Name", { name: "name", required: true, placeholder: "support-agent" }),
        field("Calls per minute", { name: "rate", type: "number", min: 1, value: 60, required: true }),
      ], "Create agent", async ({ name, rate }) => {
        showKey(await api("POST", "agents", { name, ratePerMinute: Number(rate) }));
        await render();
      })),
      table(["Agent", "Calls/min", "May call", ""], agents.map((a) => [
        el("strong", {}, a.name),
        num(a.ratePerMinute),
        el("td", {}, Object.entries(a.grants).map(([s, tools]) => el("div", {}, `${s}: ${tools.includes("*") ? "all approved tools" : tools.join(", ")}`)),
          servers.length && can("admin") ? el("details", {}, el("summary", {}, "Change access"), form([
            el("label", {}, "Server", el("select", { name: "server" }, servers.map((s) => el("option", {}, s.slug)))),
            field("Tools: * for all, blank for none", { name: "tools", placeholder: "lookup_customer, …" }),
          ], "Save", async ({ server, tools = "" }) => {
            await api("PUT", `agents/${enc(a.name)}/grants/${enc(server)}`, { tools: tools.split(",").map((t) => t.trim()).filter(Boolean) });
            await render();
          })) : null),
        el("div", { className: "actions" }, ifAdmin(
          button("New key", async () => showKey(await api("POST", `agents/${enc(a.name)}/rotate-key`)), `Replace the key for ${a.name}? The old one stops working at once.`),
          button("Delete", async () => { await api("DELETE", `agents/${enc(a.name)}`); if (key?.name === a.name) freshKey = null; }, `Delete ${a.name}? Its key stops working at once.`))),
      ]), "No agents yet. Create one above."),
    ];
  },

  async approvals() {
    const approvals = await api("GET", "approvals");
    const decide = (p, verb) => () => api("POST", `approvals/${p.id}/${verb}`);
    return [
      el("h2", {}, "Approvals"),
      el("p", {}, "Calls to tools marked “Ask before each call”. An approval covers one call with exactly these arguments. ",
        button("Refresh", () => {})),
      table(["Request", "Agent", "Tool", "Arguments", "Status", ""], approvals.map((p) => [
        el("td", { className: "num" }, `#${p.id}`, note(when(p.createdAt))),
        p.agent, `${p.server}__${p.tool}`,
        p.arguments ? el("pre", {}, visible(p.arguments)) : el("span", { className: "bad" }, "Cannot be decrypted: reject this"),
        el("td", {}, el("span", { className: { pending: "warn", rejected: "bad" }[p.status] ?? "good" }, p.status), note(p.decidedBy && `by ${p.decidedBy}`), note(`until ${when(p.expiresAt)}`)),
        el("div", { className: "actions" },
          p.status === "pending" && p.arguments ? button("Approve", decide(p, "approve")) : null,
          p.status === "pending" || p.status === "approved" ? button("Reject", decide(p, "reject")) : null),
      ]), "Nothing is waiting. Mark a tool under Tools to be asked before each call."),
    ];
  },

  async admins() {
    const [admins, changes] = await Promise.all([api("GET", "admins"), api("GET", "changes")]);
    return [
      el("h2", {}, "Admins"),
      freshKey && el("div", { className: "key" }, `Token for ${freshKey.name}. Copy it now, it is not shown again: `, el("code", {}, freshKey.token)),
      form([
        field("Name", { name: "name", required: true, placeholder: "ada" }),
        el("label", {}, "Role", el("select", { name: "role" }, roles.map((r) => el("option", {}, r)))),
      ], "Create admin", async (input) => { freshKey = await api("POST", "admins", input); await render(); }),
      el("p", {}, "A viewer sees everything except call arguments and this page. An approver also decides on calls. An admin can change anything. The token the hub was started with is always an admin, called root."),
      table(["Name", "Role", "Created", ""], admins.map((a) => [
        el("strong", {}, a.name), a.role, when(a.createdAt),
        button("Delete", async () => { await api("DELETE", `admins/${enc(a.name)}`); freshKey = null; }, `Delete ${a.name}? Their token stops working at once.`),
      ]), "Only root so far."),
      el("h2", { className: "later" }, "Changes"),
      table(["Time", "Admin", "Change", "To"], changes.map((c) => [num(when(c.at)), c.admin, c.action, c.target]), "Nothing has been changed yet."),
      changes.length === 100 ? el("p", {}, "Showing the latest 100. The API can page further back.") : null,
    ];
  },

  async calls() {
    const status = query.calls ?? "";
    const calls = await api("GET", `calls?status=${enc(status)}`);
    const select = el("select", { name: "status" }, ["", "ok", "tool_error", "upstream_error", "denied", "rate_limited", "approval_required", "rejected"]
      .map((s) => el("option", { value: s, selected: s === status }, s || "any")));
    return [
      el("h2", {}, "Calls"),
      form([el("label", {}, "Status", select)], "Filter", ({ status: s }) => { query.calls = s ?? ""; return render(); }),
      table(["Time", "Agent", "Tool", "Status", "Latency"], calls.map((c) => [
        num(when(c.at)), c.agent, `${c.server}__${c.tool}`,
        el("td", {}, el("span", { className: { ok: "good", tool_error: "bad", upstream_error: "bad" }[c.status] ?? "warn" }, c.status), note(c.error)),
        num(`${c.latencyMs} ms`),
      ]), "No calls to show."),
      calls.length === 100 ? el("p", {}, "Showing the latest 100. The API can page further back.") : null,
    ];
  },
};

let draft = null; // a registry entry being registered
let freshKey = null; // a new key or token, shown until you leave the page
const needs = { registry: "admin", approvals: "approver", admins: "admin" }; // role to see a page

function signIn() {
  return [el("h2", {}, "Sign in"), form(
    [field("Admin token", { name: "token", type: "password", required: true, autocomplete: "current-password" })],
    "Sign in", ({ token }) => { sessionStorage.setItem(TOKEN, token); return render(); })];
}

let drawing = 0;
async function render() {
  const mine = ++drawing;
  const signedIn = sessionStorage.getItem(TOKEN) !== null;
  $("nav").hidden = $("sign-out").hidden = !signedIn;
  try {
    if (signedIn) me ??= await api("GET", "me");
  } catch (err) {
    return notify(err);
  }
  if (mine !== drawing) return;
  const wanted = location.hash.slice(1);
  const page = wanted in pages && can(needs[wanted] ?? "viewer") ? wanted : "servers";
  for (const a of $("nav").children) {
    a.hidden = !can(needs[a.hash.slice(1)] ?? "viewer");
    if (a.hash === `#${page}`) a.setAttribute("aria-current", "page");
    else a.removeAttribute("aria-current");
  }
  try {
    const content = signedIn ? await pages[page]() : signIn();
    if (mine === drawing) $("main").replaceChildren(...content.flat().filter(Boolean)); // else a newer page won
  } catch (err) {
    notify(err);
  }
}

$("sign-out").onclick = () => { sessionStorage.removeItem(TOKEN); me = freshKey = null; render(); };
addEventListener("hashchange", () => { freshKey = null; if (location.hash !== "#servers") draft = null; $("notice").hidden = true; render(); });
render();
