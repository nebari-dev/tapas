-- +goose Up
-- Workflows: workflow folders their publishers shared (workflows.enabled).
-- A row of workflow_versions is one published version and is never updated
-- or deleted on its own. The folder is in an OCI registry, not here:
-- repository is where it was pushed and digest its manifest digest, which
-- every install pulls by. content is what the folder holds (JSON: SKILL.md
-- name and description, workflow.yaml, file list) and content_digest its
-- files' hash, the same for the same files. template is the publisher's.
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
    workflow_id    TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    version        BIGINT NOT NULL,
    repository     TEXT NOT NULL,
    digest         TEXT NOT NULL,
    template       TEXT NOT NULL,
    content        TEXT NOT NULL,
    content_digest TEXT NOT NULL,
    notes          TEXT NOT NULL,
    published_at   BIGINT NOT NULL,
    PRIMARY KEY (workflow_id, version)
);

-- +goose Down
DROP TABLE workflow_versions;
DROP TABLE workflows;
