CREATE TABLE tasks (
  id               TEXT PRIMARY KEY,
  parent_id        TEXT NOT NULL DEFAULT '',
  idem_key         TEXT NOT NULL DEFAULT '',
  kind             TEXT NOT NULL,
  from_agent       TEXT NOT NULL DEFAULT '',
  to_agent         TEXT NOT NULL,
  project_root     TEXT NOT NULL,
  objective        TEXT NOT NULL,
  state            TEXT NOT NULL,
  attempt          INTEGER NOT NULL DEFAULT 0,
  reason           TEXT NOT NULL DEFAULT '',
  error_class      TEXT NOT NULL DEFAULT '',
  retry_after      TEXT NOT NULL DEFAULT '',
  packet_digest    TEXT NOT NULL DEFAULT '',
  packet_json      TEXT NOT NULL DEFAULT '',
  verdict_json     TEXT NOT NULL DEFAULT '',
  result_json      TEXT NOT NULL DEFAULT '',
  run_json         TEXT NOT NULL DEFAULT '',
  owner_pid        INTEGER NOT NULL DEFAULT 0,
  owner_start      TEXT NOT NULL DEFAULT '',
  owner_nonce      TEXT NOT NULL DEFAULT '',
  cancel_requested INTEGER NOT NULL DEFAULT 0,
  created_at       TEXT NOT NULL,
  updated_at       TEXT NOT NULL
);
CREATE INDEX tasks_idem ON tasks(idem_key);
CREATE INDEX tasks_project_created ON tasks(project_root, created_at);
CREATE INDEX tasks_state ON tasks(state);

CREATE TABLE task_events (
  id         INTEGER PRIMARY KEY AUTOINCREMENT,
  task_id    TEXT NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  attempt    INTEGER NOT NULL,
  at         TEXT NOT NULL,
  kind       TEXT NOT NULL,
  from_state TEXT NOT NULL DEFAULT '',
  to_state   TEXT NOT NULL DEFAULT '',
  text       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX task_events_task ON task_events(task_id, id);

CREATE TABLE slots (
  task_id     TEXT PRIMARY KEY,
  owner_pid   INTEGER NOT NULL,
  owner_start TEXT NOT NULL,
  owner_nonce TEXT NOT NULL,
  claimed_at  TEXT NOT NULL
);
