-- +goose Up
-- The next steps the facilitator proposed last in a talk and who accepted
-- them. steps is a JSON array of {what, owner, due} (owner a person's name,
-- due a YYYY-MM-DD date); steps_rev counts proposals from 1 (0: none yet).
-- starter_accepted and invitee_accepted are the rev each person accepted.
-- agreed_at is set once both accepted the same rev; the talk then takes
-- no more messages or proposals.
ALTER TABLE talks ADD COLUMN steps TEXT NOT NULL DEFAULT '[]';
ALTER TABLE talks ADD COLUMN steps_rev BIGINT NOT NULL DEFAULT 0;
ALTER TABLE talks ADD COLUMN starter_accepted BIGINT NOT NULL DEFAULT 0;
ALTER TABLE talks ADD COLUMN invitee_accepted BIGINT NOT NULL DEFAULT 0;
ALTER TABLE talks ADD COLUMN agreed_at BIGINT;
-- +goose Down
ALTER TABLE talks DROP COLUMN agreed_at;
ALTER TABLE talks DROP COLUMN invitee_accepted;
ALTER TABLE talks DROP COLUMN starter_accepted;
ALTER TABLE talks DROP COLUMN steps_rev;
ALTER TABLE talks DROP COLUMN steps;
