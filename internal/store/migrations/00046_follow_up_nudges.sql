-- +goose Up
-- When an overdue follow-up was last looked at for a nudge (Unix
-- milliseconds; NULL never), and the stored id of the plan that nudges the
-- person about it ('' none).
ALTER TABLE follow_ups ADD COLUMN nudged_at BIGINT;
ALTER TABLE follow_ups ADD COLUMN nudge_plan TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE follow_ups DROP COLUMN nudge_plan;
ALTER TABLE follow_ups DROP COLUMN nudged_at;
