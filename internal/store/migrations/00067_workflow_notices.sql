-- +goose Up
-- workflow_notices: each thing a job's run told a person on the platform
-- (person, a people.name): one line of text and an optional link inside
-- the platform. Nothing answers it. asked_as is how the run named the
-- person ("owner" or the username it gave). run_id is the run that told
-- ('' when it named none). The rows go with their job (ON DELETE CASCADE
-- when it is purged).
CREATE TABLE workflow_notices (
    id         TEXT PRIMARY KEY,
    job_id     TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    run_id     TEXT NOT NULL,
    owner      TEXT NOT NULL,
    person     TEXT NOT NULL,
    asked_as   TEXT NOT NULL,
    text       TEXT NOT NULL,
    link       TEXT NOT NULL,
    created_at BIGINT NOT NULL
);
CREATE INDEX workflow_notices_person ON workflow_notices (person, created_at);

-- +goose Down
DROP INDEX workflow_notices_person;
DROP TABLE workflow_notices;
