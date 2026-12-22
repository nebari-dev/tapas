-- +goose Up
-- Workflows: the catalogue of shared workflows (workflows.enabled). The
-- files are not here: each version is a nebi bundle in an OCI registry, and
-- a row of workflow_versions is its pull reference, repository@digest, with
-- the bundle's content tag (nebi's sha-<12 hex>) and the publisher's note
-- on what changed. A version row is never updated. name is SKILL.md's name,
-- unique per publisher; latest is the newest version, 0 before the first.
-- Times are Unix milliseconds.
CREATE TABLE workflows (
    id          TEXT PRIMARY KEY,
    publisher   TEXT NOT NULL,
    name        TEXT NOT NULL,
    description TEXT NOT NULL,
    latest      BIGINT NOT NULL,
    created_at  BIGINT NOT NULL,
    updated_at  BIGINT NOT NULL,
    UNIQUE (publisher, name)
);

CREATE TABLE workflow_versions (
    workflow_id  TEXT NOT NULL REFERENCES workflows (id) ON DELETE CASCADE,
    version      BIGINT NOT NULL,
    repository   TEXT NOT NULL,
    digest       TEXT NOT NULL,
    tag          TEXT NOT NULL,
    changes      TEXT NOT NULL,
    published_at BIGINT NOT NULL,
    PRIMARY KEY (workflow_id, version)
);

-- +goose Down
DROP TABLE workflow_versions;
DROP TABLE workflows;
