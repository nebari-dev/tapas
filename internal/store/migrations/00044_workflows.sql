-- +goose Up
-- Workflows: jobs their publishers shared (jobs.sharing.enabled). A row of
-- workflow_versions is one published version and is never updated or
-- deleted on its own: spec is the job spec a copy runs (JSON, with no
-- variables), source the one file it runs and source_name that file's name.
-- latest is the newest version. Times are Unix milliseconds.
CREATE TABLE workflows (
    id           TEXT PRIMARY KEY,
    publisher    TEXT NOT NULL,
    name         TEXT NOT NULL,
    display_name TEXT NOT NULL,
    description  TEXT NOT NULL,
    latest       BIGINT NOT NULL,
    created_at   BIGINT NOT NULL,
    updated_at   BIGINT NOT NULL,
    UNIQUE (publisher, name)
);

CREATE TABLE workflow_versions (
    workflow_id  TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    version      BIGINT NOT NULL,
    spec         TEXT NOT NULL,
    source_name  TEXT NOT NULL,
    source       BYTEA NOT NULL,
    notes        TEXT NOT NULL,
    published_at BIGINT NOT NULL,
    PRIMARY KEY (workflow_id, version)
);

-- +goose Down
DROP TABLE workflow_versions;
DROP TABLE workflows;
