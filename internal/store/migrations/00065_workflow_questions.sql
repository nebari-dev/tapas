-- +goose Up
-- workflow_questions: each question a job's run asked a person on the
-- platform (person, a people.name), and how it ended. state is open,
-- answered, declined, overdue (its due_at passed) or withdrawn (its job was
-- deleted); answered_at is when it left open. asked_as is how the run named
-- the person ("owner" or the username it gave), the only thing about them
-- the run is shown. choices is a JSON list of text. correlation is the
-- run's own key. run_id is the run that asked ('' when it named none);
-- woke_run the run its answer started ('' for none). The rows go with
-- their job (ON DELETE CASCADE when it is purged).
CREATE TABLE workflow_questions (
    id          TEXT PRIMARY KEY,
    job_id      TEXT NOT NULL REFERENCES jobs (id) ON DELETE CASCADE,
    run_id      TEXT NOT NULL,
    owner       TEXT NOT NULL,
    person      TEXT NOT NULL,
    asked_as    TEXT NOT NULL,
    text        TEXT NOT NULL,
    context     TEXT NOT NULL,
    choices     TEXT NOT NULL,
    correlation TEXT NOT NULL,
    due_at      BIGINT,
    state       TEXT NOT NULL,
    answer      TEXT NOT NULL,
    answered_at BIGINT,
    woke_run    TEXT NOT NULL,
    created_at  BIGINT NOT NULL
);
CREATE INDEX workflow_questions_person ON workflow_questions (person, state);
CREATE INDEX workflow_questions_job ON workflow_questions (job_id, person, created_at);
CREATE INDEX workflow_questions_due ON workflow_questions (state, due_at);
CREATE INDEX workflow_questions_woke ON workflow_questions (woke_run);

-- +goose Down
DROP INDEX workflow_questions_woke;
DROP INDEX workflow_questions_due;
DROP INDEX workflow_questions_job;
DROP INDEX workflow_questions_person;
DROP TABLE workflow_questions;
