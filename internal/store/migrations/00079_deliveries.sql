-- +goose Up
-- What a person is to be told about something that waits for them
-- (internal/deliver), until a channel delivers it. kind is waiting,
-- reminder or info; item names what it is about (question/<id>,
-- run/<id>); origin says who it comes from (deliver.AskedBy) and words are
-- the item's text, both written by someone else; link is a path inside the
-- platform. Nothing is sent before send_at nor after due_at
-- (NULL: no due date). held_until and tries space out what failed. state is
-- pending until a channel delivered it (sent, with that channel's name) or
-- its item ended (ended).
CREATE TABLE deliveries (
    kind       TEXT NOT NULL,
    item       TEXT NOT NULL,
    person     TEXT NOT NULL,
    origin     TEXT NOT NULL,
    words      TEXT NOT NULL,
    link       TEXT NOT NULL,
    due_at     BIGINT, -- Unix milliseconds
    send_at    BIGINT NOT NULL,
    held_until BIGINT NOT NULL,
    tries      BIGINT NOT NULL,
    state      TEXT NOT NULL,
    channel    TEXT NOT NULL,
    PRIMARY KEY (item, kind)
);
CREATE INDEX deliveries_pending ON deliveries (send_at) WHERE state = 'pending';
-- The open questions no Slack card showed yet wait here from now on, and
-- the claims slack_questions held on them go; slack_questions keeps the
-- cards that were posted and the questions asked before it, never sent.
-- Their origin names the job by its name: its display name is in its spec.
DELETE FROM slack_questions WHERE ts = '' AND ended = 0;
INSERT INTO deliveries (kind, item, person, origin, words, link, due_at, send_at, held_until, tries, state, channel)
SELECT 'waiting', 'question/' || q.id, q.person,
    CASE WHEN q.owner = q.person THEN 'Your workflow ' || j.name || ' asks:'
    ELSE COALESCE(NULLIF(p.display_name, ''), NULLIF(p.username, ''), q.owner) || '''s workflow ' || j.name || ' asks:' END,
    q.text, '/questions/' || q.id, q.due_at, q.created_at, 0, 0, 'pending', ''
FROM workflow_questions q
JOIN jobs j ON j.id = q.job_id
LEFT JOIN people p ON p.name = q.owner
WHERE q.state = 'open' AND NOT EXISTS (SELECT 1 FROM slack_questions s WHERE s.question_id = q.id);

-- +goose Down
DROP INDEX deliveries_pending;
DROP TABLE deliveries;
