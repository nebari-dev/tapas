-- +goose Up
-- A plan withdrawn by whoever asked for it (or never approvable once stored)
-- ends failed like one whose change failed, but nobody decided it: withdrawn
-- keeps it out of the person's list of decided plans. Decided plans are kept
-- 30 days and listed by owner, newest decision first, so they are indexed so.
ALTER TABLE plans ADD COLUMN withdrawn BOOLEAN NOT NULL DEFAULT FALSE;
CREATE INDEX plans_owner_decided_at ON plans (owner, decided_at);

-- +goose Down
DROP INDEX plans_owner_decided_at;
ALTER TABLE plans DROP COLUMN withdrawn;
