-- +goose Up
-- The model ids the key manager listed for a person, and when. One row per person,
-- keyed by the person's name as person_offline_tokens is; the user-remove path
-- deletes it. Reading it never calls the key manager.
CREATE TABLE person_models (
    person     TEXT PRIMARY KEY,
    models     TEXT NOT NULL,        -- a JSON array of model ids, in the key manager's order
    fetched_at BIGINT NOT NULL       -- Unix milliseconds
);
-- +goose Down
DROP TABLE person_models;
