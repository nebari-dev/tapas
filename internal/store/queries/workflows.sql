-- name: InsertWorkflow :execrows
INSERT INTO workflows (id, publisher, name, description, latest, created_at, updated_at, source_kind, source_url, source_path)
VALUES ($1, $2, $3, $4, 0, $5, $5, $6, $7, $8)
ON CONFLICT (publisher, name) DO NOTHING;

-- name: GetWorkflow :one
SELECT * FROM workflows WHERE id = $1;

-- name: GetWorkflowByPublisherName :one
SELECT * FROM workflows WHERE publisher = $1 AND name = $2;

-- Moves the workflow to its next version, only from the latest the caller
-- read: no row means another publish came first.
-- name: AdvanceWorkflow :execrows
UPDATE workflows SET latest = $1, description = $2, updated_at = $3
WHERE id = $4 AND latest = $5;

-- Every workflow with a version, newest change first.
-- name: ListWorkflows :many
SELECT * FROM workflows WHERE latest > 0 ORDER BY updated_at DESC, id;

-- Every workflow one person published.
-- name: ListWorkflowsByPublisher :many
SELECT * FROM workflows WHERE publisher = $1 ORDER BY id;

-- name: InsertWorkflowVersion :exec
INSERT INTO workflow_versions (workflow_id, version, repository, digest, tag, changes, published_at, source_revision)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: GetWorkflowVersion :one
SELECT * FROM workflow_versions WHERE workflow_id = $1 AND version = $2;

-- A workflow's versions, newest first.
-- name: ListWorkflowVersions :many
SELECT * FROM workflow_versions WHERE workflow_id = $1 ORDER BY version DESC;

-- name: DeleteWorkflowVersions :exec
DELETE FROM workflow_versions WHERE workflow_id = $1;

-- name: DeleteWorkflow :execrows
DELETE FROM workflows WHERE id = $1;
