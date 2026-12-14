CREATE TABLE checkpoints (
  id              TEXT PRIMARY KEY,
  task_id         TEXT NOT NULL DEFAULT '',
  project_root    TEXT NOT NULL,
  created_at      TEXT NOT NULL,
  lead            TEXT NOT NULL DEFAULT '',
  session_ref     TEXT NOT NULL DEFAULT '',
  head            TEXT NOT NULL DEFAULT '',
  branch          TEXT NOT NULL DEFAULT '',
  objective       TEXT NOT NULL DEFAULT '',
  note            TEXT NOT NULL DEFAULT '',
  next_action     TEXT NOT NULL DEFAULT '',
  owns_json       TEXT NOT NULL DEFAULT '[]',
  verified_test   TEXT NOT NULL DEFAULT '',
  verified_exit   INTEGER NOT NULL DEFAULT -1,
  state_digest    TEXT NOT NULL,
  ignored_count   INTEGER NOT NULL DEFAULT 0,
  entries_json    TEXT NOT NULL
);
CREATE INDEX checkpoints_project ON checkpoints(project_root, created_at);
