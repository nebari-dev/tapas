-- +goose Up
-- The Git repository Tapas keeps for an app people edit together (its code:
-- model.Source.Managed). Only the gateway reads and writes it; it is backed
-- up with the database. Objects are stored as they hash (type and content);
-- refs are the branches, moved only from the value the writer read.
CREATE TABLE app_repo_objects (
    app_id TEXT NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    hash TEXT NOT NULL,
    type INTEGER NOT NULL,
    data BYTEA NOT NULL,
    PRIMARY KEY (app_id, hash)
);

CREATE TABLE app_repo_refs (
    app_id TEXT NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    name TEXT NOT NULL,
    hash TEXT NOT NULL,
    PRIMARY KEY (app_id, name)
);

-- The token an app's (and its previews') clone step reads the repository
-- with, as a SHA-256 hash only; generation says which one the Secret holds.
CREATE TABLE app_repo_tokens (
    app_id TEXT PRIMARY KEY REFERENCES apps (id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL,
    generation BIGINT NOT NULL
);

-- The app's history: each version the live app ran, who made it (by), how
-- (kind: import, publish, restore) and, for a published draft, its author.
CREATE TABLE app_versions (
    id TEXT PRIMARY KEY,
    app_id TEXT NOT NULL REFERENCES apps (id) ON DELETE CASCADE,
    commit_hash TEXT NOT NULL,
    kind TEXT NOT NULL,
    by_person TEXT NOT NULL,
    author TEXT NOT NULL DEFAULT '',
    draft TEXT NOT NULL DEFAULT '',
    title TEXT NOT NULL DEFAULT '',
    restored_from TEXT NOT NULL DEFAULT '',
    created_at BIGINT NOT NULL
);
CREATE INDEX app_versions_app ON app_versions (app_id, created_at);

-- +goose Down
DROP TABLE app_versions;
DROP TABLE app_repo_tokens;
DROP TABLE app_repo_refs;
DROP TABLE app_repo_objects;
