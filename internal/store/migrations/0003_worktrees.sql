CREATE TABLE worktrees (
  id              TEXT PRIMARY KEY,
  repo_root       TEXT NOT NULL,
  name            TEXT NOT NULL,
  path            TEXT NOT NULL,
  branch          TEXT NOT NULL,
  base_commit     TEXT NOT NULL,
  owner_agent     TEXT NOT NULL DEFAULT '',
  owns_json       TEXT NOT NULL DEFAULT '[]',
  exported_digest TEXT NOT NULL DEFAULT '',
  exported_path   TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL,
  UNIQUE(repo_root, name)
);
