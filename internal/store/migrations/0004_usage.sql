CREATE TABLE usage (
  task_id            TEXT PRIMARY KEY,
  route              TEXT NOT NULL,
  day                TEXT NOT NULL,
  billing            TEXT NOT NULL,
  reserved_usd       REAL NOT NULL DEFAULT 0,
  estimated_usd      REAL NOT NULL DEFAULT 0,
  input_tokens       INTEGER NOT NULL DEFAULT 0,
  cached_tokens      INTEGER NOT NULL DEFAULT 0,
  output_tokens      INTEGER NOT NULL DEFAULT 0,
  source             TEXT NOT NULL DEFAULT '',
  settled            INTEGER NOT NULL DEFAULT 0,
  created_at         TEXT NOT NULL
);
CREATE INDEX usage_day ON usage(day, route);
