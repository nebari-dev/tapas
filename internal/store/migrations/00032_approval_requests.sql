-- +goose Up
-- Business approval requests that apps ask people to decide
-- (internal/approvals). steps is JSON: each step's approvers and its one
-- decision. step is the index of the step waiting for a decision. Times are
-- Unix milliseconds; decided_at is NULL while pending, callback_due NULL
-- when no callback is owed to the app.
CREATE TABLE approval_requests (
    id                TEXT PRIMARY KEY,
    app_namespace     TEXT NOT NULL,
    app_name          TEXT NOT NULL,
    app_short         TEXT NOT NULL,
    app_owner         TEXT NOT NULL,
    app_display       TEXT NOT NULL,
    app_owner_name    TEXT NOT NULL,
    requester         TEXT NOT NULL,
    requester_name    TEXT NOT NULL,
    title             TEXT NOT NULL,
    details           TEXT NOT NULL,
    external_ref      TEXT NOT NULL,
    callback_path     TEXT NOT NULL,
    state             TEXT NOT NULL,
    step              BIGINT NOT NULL,
    steps             TEXT NOT NULL,
    created_at        BIGINT NOT NULL,
    expires_at        BIGINT NOT NULL,
    decided_at        BIGINT,
    callback_due      BIGINT,
    callback_attempts BIGINT NOT NULL DEFAULT 0
);
CREATE INDEX approval_requests_app ON approval_requests (app_namespace, app_name, state);
CREATE INDEX approval_requests_owner ON approval_requests (app_owner, state);
CREATE INDEX approval_requests_expiry ON approval_requests (state, expires_at);
CREATE INDEX approval_requests_decided_at ON approval_requests (decided_at);
CREATE INDEX approval_requests_callback_due ON approval_requests (callback_due);

-- Who may decide each step, kind 'person' (a person's name) or 'group' (a
-- provider group): the index a person's inbox is read from.
CREATE TABLE approval_approvers (
    request_id TEXT NOT NULL,
    step       BIGINT NOT NULL,
    kind       TEXT NOT NULL,
    name       TEXT NOT NULL,
    PRIMARY KEY (request_id, step, kind, name)
);
CREATE INDEX approval_approvers_name ON approval_approvers (kind, name);

-- +goose Down
DROP INDEX approval_approvers_name;
DROP TABLE approval_approvers;
DROP INDEX approval_requests_callback_due;
DROP INDEX approval_requests_decided_at;
DROP INDEX approval_requests_expiry;
DROP INDEX approval_requests_app;
DROP INDEX approval_requests_owner;
DROP TABLE approval_requests;
