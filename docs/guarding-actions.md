# Guarding individual actions

A grant decides **which tools** an agent has, not what it does with them: one that may issue refunds
can issue a wrong one. There are two ways to guard each action, and they work together.

| | In the hub | With LLM ToolCall |
| --- | --- | --- |
| A person approves each call | Yes | Yes |
| Rules, such as "refuse over £100" | No | Yes |
| The same request does not pay twice | No: a repeat needs a new approval | Yes: it returns the first result |
| Can the agent's own program skip it? | No | Yes |
| Works with | Any MCP client | Python agents |

## Approval in the hub

Under Tools, choose **Ask before each call**. A call to that tool then waits under Approvals:

![The Approvals page: a refund of 35 waiting with Approve and Reject buttons, one of 2000 rejected and one of 20 used](images/approvals.png)

The agent is told that the call is waiting and has not run. After you approve it, the agent makes
the same call again and it runs, once. Different arguments, or a second call, need a new approval.

Your agent has to come back: the hub cannot wake it. Tell it to stop and report that it is waiting,
or have your program repeat the call later. Requests and unused approvals expire after
`MCPHUB_APPROVAL_TTL`, one hour by default.

## Rules and duplicates, with LLM ToolCall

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

- **LLM ToolCall can be bypassed by the agent's own program.** LLM ToolCall runs inside that program, which
  also holds the MCPHub key. It guards against a model that makes mistakes or is misled, not against
  someone who controls the code. Grant only the tools the agent needs, so that the key alone cannot
  do much, and use approval in the hub for anything serious.
- **A permitted mistake still happens.** A £100 limit does not catch £30 where £20 was due. Write
  the rule against the real order, or let the approver check it.
- **Remembering needs storage.** The example keeps its state in memory. Give the `Gateway` a
  `SqliteStore` or `PostgresStore`, or a restart forgets which refunds were made.
