-- +goose Up
-- The models of the chat and the coding agents a platform admin set on
-- Settings > Models, used in place of ai.agent.model, ai.agent.models and
-- ai.agent.imageModels in the platform config. One row or none; none means
-- the config's lists apply. Apart from ai_settings, so the models can be
-- set while the provider and key stay the platform config's. models and
-- image_models are JSON arrays of model ids. rev changes on every write.
CREATE TABLE ai_agent_models (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    model TEXT NOT NULL,
    models TEXT NOT NULL,
    image_models TEXT NOT NULL,
    rev TEXT NOT NULL,
    updated_at BIGINT NOT NULL
);

-- +goose Down
DROP TABLE ai_agent_models;
