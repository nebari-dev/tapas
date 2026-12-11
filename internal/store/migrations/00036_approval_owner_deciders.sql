-- +goose Up
-- The name of the app's owner, as approvers see it (internal/approvals),
-- the owner's pending requests counted for their cap, and who decided a
-- step of each request, so an inbox leaves out what its person decided
-- before it counts its places.
ALTER TABLE approval_requests ADD COLUMN app_owner_name TEXT NOT NULL DEFAULT '';
CREATE INDEX approval_requests_owner ON approval_requests (app_owner, state);

CREATE TABLE approval_deciders (
    request_id TEXT NOT NULL,
    person     TEXT NOT NULL,
    PRIMARY KEY (request_id, person)
);

-- +goose Down
DROP TABLE approval_deciders;
DROP INDEX approval_requests_owner;
ALTER TABLE approval_requests DROP COLUMN app_owner_name;
