CREATE TABLE IF NOT EXISTS servers (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  slug            TEXT NOT NULL UNIQUE,
  name            TEXT NOT NULL,
  description     TEXT NOT NULL,
  url             TEXT NOT NULL,
  tags            TEXT NOT NULL,             -- JSON array of strings
  auth_header     TEXT NOT NULL DEFAULT '',
  auth_value      BLOB,                      -- AES-256-GCM sealed
  enabled         INTEGER NOT NULL DEFAULT 1,
  synced          INTEGER NOT NULL DEFAULT 0, -- 1 once tools were first listed
  health          TEXT NOT NULL DEFAULT 'unknown',
  last_error      TEXT NOT NULL DEFAULT '',
  last_checked_at INTEGER,                   -- unix milliseconds
  latency_ms      INTEGER NOT NULL DEFAULT 0,
  checks_total    INTEGER NOT NULL DEFAULT 0,
  checks_ok       INTEGER NOT NULL DEFAULT 0,
  created_at      INTEGER NOT NULL
);

-- A tool is callable only while approved_hash = hash.
CREATE TABLE IF NOT EXISTS tools (
  server_id     INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
  name          TEXT NOT NULL,
  description   TEXT NOT NULL,
  definition    TEXT NOT NULL,               -- latest MCP tool definition, JSON
  hash          TEXT NOT NULL,               -- SHA-256 of definition
  approved_hash TEXT,                        -- NULL when never approved
  PRIMARY KEY (server_id, name)
);

CREATE TABLE IF NOT EXISTS agents (
  id              INTEGER PRIMARY KEY AUTOINCREMENT,
  name            TEXT NOT NULL UNIQUE,
  key_hash        BLOB NOT NULL UNIQUE,      -- SHA-256 of the API key
  rate_per_minute INTEGER NOT NULL,
  created_at      INTEGER NOT NULL
);

-- tool = '*' grants every approved tool on the server.
CREATE TABLE IF NOT EXISTS grants (
  agent_id  INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
  tool      TEXT NOT NULL,
  PRIMARY KEY (agent_id, server_id, tool)
);

-- Names, not foreign keys: the log outlives the agents and servers in it.
CREATE TABLE IF NOT EXISTS calls (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  at         INTEGER NOT NULL,
  agent      TEXT NOT NULL,
  server     TEXT NOT NULL,
  tool       TEXT NOT NULL,
  status     TEXT NOT NULL,
  latency_ms INTEGER NOT NULL,
  error      TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS calls_at ON calls(at);

-- Tools whose every call waits for a person. Kept apart from tools so that a
-- server cannot clear the mark by withdrawing a tool and listing it again.
CREATE TABLE IF NOT EXISTS guarded_tools (
  server_id INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
  tool      TEXT NOT NULL,
  PRIMARY KEY (server_id, tool)
);

-- One call waiting for, or holding, a decision. Rows are deleted once expired.
CREATE TABLE IF NOT EXISTS approvals (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  agent_id   INTEGER NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  server_id  INTEGER NOT NULL REFERENCES servers(id) ON DELETE CASCADE,
  tool       TEXT NOT NULL,
  tool_hash  TEXT NOT NULL,                  -- the definition the call was made against
  arguments  BLOB NOT NULL,                  -- AES-256-GCM sealed JSON
  status     TEXT NOT NULL,
  created_at INTEGER NOT NULL,
  expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS approvals_agent ON approvals(agent_id, status);

-- People. The token in MCPHUB_ADMIN_TOKEN is not here: it is always "root".
CREATE TABLE IF NOT EXISTS admins (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  name       TEXT NOT NULL UNIQUE,
  role       TEXT NOT NULL,
  token_hash BLOB NOT NULL UNIQUE,           -- SHA-256 of the token
  created_at INTEGER NOT NULL
);

-- What admins changed. Names, not foreign keys, as in calls. Never pruned.
CREATE TABLE IF NOT EXISTS audit (
  id     INTEGER PRIMARY KEY AUTOINCREMENT,
  at     INTEGER NOT NULL,
  admin  TEXT NOT NULL,
  action TEXT NOT NULL,
  target TEXT NOT NULL
);

-- A server the hub has signed in to with OAuth. One sign-in serves all agents.
CREATE TABLE IF NOT EXISTS oauth (
  server_id    INTEGER PRIMARY KEY REFERENCES servers(id) ON DELETE CASCADE,
  grant_data   BLOB NOT NULL,                -- AES-256-GCM sealed JSON: client and tokens
  connected_at INTEGER NOT NULL              -- also tells one sign-in from the next
);
