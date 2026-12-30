"""MCPHub decides which tools an agent has. LLM ToolCall decides whether each call goes ahead.

A support agent may use the refund tool, but not freely: refunds over £100 are refused, smaller
ones wait for a person, and the same refund is never paid twice. The calls are scripted, so no
model or API key is needed. The refunds are made up.

With MCPHub and examples/demo-server running:

    pip install "llm-toolcall[mcp]"
    MCPHUB_ADMIN_TOKEN=... python examples/guarded_refunds.py
"""

import asyncio
import json
import os
import time
import urllib.error
import urllib.request

from llm_toolcall import Agent, Gateway, Principal, RiskTier
from llm_toolcall.mcp import MCPToolPolicy, import_mcp_tools
from llm_toolcall.policy import Control, Decision, Policy, PolicyRequest
from mcp import Client
from mcp.client.streamable_http import create_mcp_http_client, streamable_http_client

HUB = os.environ.get("MCPHUB_URL", "http://127.0.0.1:8080")
DEMO = os.environ.get("DEMO_URL", "http://127.0.0.1:9000/mcp")
REFUND = "hub_shop__refund_order"


def admin(method: str, path: str, body: dict | None = None) -> dict | list | None:
    request = urllib.request.Request(
        f"{HUB}/api/{path}",
        method=method,
        data=json.dumps(body).encode() if body is not None else None,
        headers={"Authorization": f"Bearer {os.environ['MCPHUB_ADMIN_TOKEN']}"},
    )
    with urllib.request.urlopen(request) as response:
        return json.loads(response.read() or "null")


def refund_limit(request: PolicyRequest) -> Decision | None:
    if request.tool.name == REFUND and request.arguments["amount"] > 100:
        return Decision(Control.DENY, "refunds over £100 are not allowed")
    return None


async def run_agent(api_key: str) -> None:
    headers = {"Authorization": f"Bearer {api_key}"}
    async with (
        create_mcp_http_client(headers=headers) as http,
        Client(streamable_http_client(f"{HUB}/mcp", http_client=http)) as hub,
    ):
        # Put the tools that MCPHub grants behind LLM ToolCall, each with its own risk tier.
        # IRREVERSIBLE tools wait for approval. In production, give the Gateway a store that
        # survives a restart, or it forgets which refunds were made.
        gateway = Gateway(policy=Policy(rules=[refund_limit]))
        await import_mcp_tools(
            hub,
            gateway,
            server="hub",
            owner="support",
            allow={
                "shop__lookup_customer": MCPToolPolicy(RiskTier.READ),
                "shop__refund_order": MCPToolPolicy(RiskTier.IRREVERSIBLE, {"refunds:write"}),
            },
        )
        session = gateway.session(
            Principal("dana", {"refunds:write"}), Agent("support", {"refunds:write"})
        )

        result = await session.call("hub_shop__lookup_customer", {"email": "ada@example.com"})
        print("look up customer: ", result.status.value, "-", result.data)

        result = await session.call(REFUND, {"orderId": "A-100", "amount": 2000})
        print("refund £2000:     ", result.status.value)

        refund = {"orderId": "A-100", "amount": 20}
        waiting = await session.call(REFUND, refund)
        print("refund £20:       ", waiting.status.value)

        # A person decides this, in your own approval screen. The agent must not reach it.
        await gateway.approve(waiting.approval_id, Principal("manager", {"refunds:write"}))
        result = await session.resume(waiting.approval_id)
        print("  once approved:  ", result.status.value, "-", result.data)

        result = await session.call(REFUND, refund)
        print("same refund again:", result.status.value, "(not paid twice)" * result.replayed)


def main() -> None:
    try:
        admin("GET", "servers/shop")
    except urllib.error.HTTPError as error:
        if error.code != 404:
            raise
        admin("POST", "servers", {"slug": "shop", "url": DEMO})
    name = f"guarded-{time.time_ns()}"
    api_key = admin("POST", "agents", {"name": name})["apiKey"]
    try:
        admin("PUT", f"agents/{name}/grants/shop", {"tools": ["lookup_customer", "refund_order"]})
        asyncio.run(run_agent(api_key))
        calls = admin("GET", f"calls?agent={name}")
        print("reached the shop: ", ", ".join(c["tool"] for c in reversed(calls)))
    finally:
        admin("DELETE", f"agents/{name}")


if __name__ == "__main__":
    main()
