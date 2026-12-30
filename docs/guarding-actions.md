# Guarding individual actions

MCPHub decides **which tools** an agent has. It does not look at what the agent does with them: one
that may issue refunds can issue a wrong one.

[LLM ToolCall](https://github.com/jana-han/LLM_ToolCall), a library by the same author, decides
**whether each call goes ahead**. The two connect over MCP, with no adapter:

```text
agent ──▶ LLM ToolCall ─────────────▶ MCPHub ───────────────▶ MCP server
          limits, approval,           grants, credentials,
          no duplicate writes         rate limit, call log
```

[`examples/guarded_refunds.py`](../examples/guarded_refunds.py) runs both against the demo shop:

| The agent tries to | Result |
| --- | --- |
| Look up a customer | Runs |
| Refund £2000 | Refused by a rule: over £100 |
| Refund £20 | Waits for a person, then runs |
| Refund the same £20 again | Returns the first result; nothing is paid |

MCPHub's log shows one lookup and one refund. The rest never left the agent's process.

With the hub and the demo server [running from source](../README.md#try-it):

```bash
pip install "llm-toolcall[mcp]"
```

```bash
python examples/guarded_refunds.py
```

## What this does not cover

- **It can be bypassed by the agent's own program.** LLM ToolCall runs inside that program, which
  also holds the MCPHub key. It guards against a model that makes mistakes or is misled, not against
  someone who controls the code. Grant only the tools the agent needs, so that the key alone cannot
  do much. Approvals in the hub itself are on the [roadmap](../README.md#roadmap).
- **A permitted mistake still happens.** A £100 limit does not catch £30 where £20 was due. Write
  the rule against the real order, or let the approver check it.
- **Remembering needs storage.** The example keeps its state in memory. Give the `Gateway` a
  `SqliteStore` or `PostgresStore`, or a restart forgets which refunds were made.
