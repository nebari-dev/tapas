-- name: UpsertAIAgentModels :exec
INSERT INTO ai_agent_models (id, model, models, image_models, rev, updated_at)
VALUES (1, $1, $2, $3, $4, $5)
ON CONFLICT (id) DO UPDATE SET model = excluded.model, models = excluded.models, image_models = excluded.image_models,
    rev = excluded.rev, updated_at = excluded.updated_at;

-- name: GetAIAgentModels :one
SELECT model, models, image_models, rev, updated_at FROM ai_agent_models WHERE id = 1;

-- name: DeleteAIAgentModels :execrows
DELETE FROM ai_agent_models WHERE id = 1;
