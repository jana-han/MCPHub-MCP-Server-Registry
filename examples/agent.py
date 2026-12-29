"""Use MCPHub from Python with the official MCP SDK. No MCPHub package is needed.

pip install "mcp>=2"
MCPHUB_AGENT_KEY=mcph_... python examples/agent.py
"""

import asyncio
import os

from mcp import Client
from mcp.client.streamable_http import create_mcp_http_client, streamable_http_client

URL = os.environ.get("MCPHUB_URL", "http://127.0.0.1:8080") + "/mcp"
HEADERS = {"Authorization": f"Bearer {os.environ['MCPHUB_AGENT_KEY']}"}


async def main() -> None:
    async with create_mcp_http_client(headers=HEADERS) as http:
        async with Client(streamable_http_client(URL, http_client=http)) as hub:
            tools = await hub.list_tools()
            print("tools: ", [tool.name for tool in tools.tools])
            result = await hub.call_tool("shop__lookup_customer", {"email": "ada@example.com"})
            print("lookup:", result.content[0].text)


asyncio.run(main())
