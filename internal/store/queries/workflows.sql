-- name: InsertWorkflow :execrows
INSERT INTO workflows (id, publisher, name, display_name, description, latest, created_at, updated_at)
VALUES ($1, $2, $3, $4, $5, 0, $6, $6)
ON CONFLICT (publisher, name) DO NOTHING;

-- name: GetWorkflow :one
SELECT * FROM workflows WHERE id = $1;

-- name: GetWorkflowByPublisherName :one
SELECT * FROM workflows WHERE publisher = $1 AND name = $2;

-- Moves the workflow to its next version, only from the latest the caller
-- read: no row means another publish came first.
-- name: AdvanceWorkflow :execrows
UPDATE workflows SET latest = $1, display_name = $2, description = $3, updated_at = $4
WHERE id = $5 AND latest = $6;

-- Every workflow, newest change first.
-- name: ListWorkflows :many
SELECT * FROM workflows WHERE latest > 0 ORDER BY updated_at DESC, id;

-- name: InsertWorkflowVersion :exec
INSERT INTO workflow_versions (workflow_id, version, spec, source_name, source, notes, published_at)
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: GetWorkflowVersion :one
SELECT * FROM workflow_versions WHERE workflow_id = $1 AND version = $2;

-- A workflow's versions without their source, newest first.
-- name: ListWorkflowVersions :many
SELECT workflow_id, version, spec, source_name, notes, published_at FROM workflow_versions
WHERE workflow_id = $1 ORDER BY version DESC;

-- name: DeleteWorkflowVersions :exec
DELETE FROM workflow_versions WHERE workflow_id = $1;

-- name: DeleteWorkflow :execrows
DELETE FROM workflows WHERE id = $1;
