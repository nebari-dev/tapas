-- +goose Up
-- What a person was shown to post in a Slack channel: post is it as JSON,
-- '' once it ended, and card where the card they pressed is. state is 0
-- while it waits for them, 1 once they pressed, 2 from just before Slack is
-- asked to post it, 3 once it ended. held_until is until when the gateway
-- that posts it has it for itself, and pressed_at when they last pressed.
CREATE TABLE slack_posts (
    id         TEXT PRIMARY KEY,
    person     TEXT NOT NULL,
    post       TEXT NOT NULL,
    card       TEXT NOT NULL,
    state      BIGINT NOT NULL,
    held_until BIGINT NOT NULL, -- Unix milliseconds
    pressed_at BIGINT NOT NULL, -- Unix milliseconds
    created_at BIGINT NOT NULL  -- Unix milliseconds
);
CREATE INDEX slack_posts_pressed ON slack_posts (held_until) WHERE state IN (1, 2);

-- +goose Down
DROP INDEX slack_posts_pressed;
DROP TABLE slack_posts;
