-- +goose Up
-- A shared connection: one account at a connector's service that an admin
-- connected once for other people, next to everyone's own connections
-- (connector_connections). It has tables of its own, so a version that does
-- not know it never takes one for a person's. id names the account for as
-- long as the row lives: a new key or token of the same account keeps it,
-- another account is another row. Approvals pin it. name is the admin's,
-- account_id and account_name what the service said of the account at the
-- sign-in ('' when it said nothing). credential is oauth (refreshed like
-- anyone's) or key (given by the service, in access_sealed, never
-- refreshed), key_header the header a key is sent in ('' for Authorization:
-- Bearer). binding is the connector's SignInBinding the credential was made
-- under. Nobody may use the connection before an admin confirmed the account
-- (confirmed_at). The other columns are as in connector_connections.
CREATE TABLE shared_connections (
    id               TEXT PRIMARY KEY,
    connector_id     TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    name             TEXT NOT NULL,
    account_id       TEXT NOT NULL,
    account_name     TEXT NOT NULL,
    credential       TEXT NOT NULL,
    key_header       TEXT NOT NULL,
    binding          TEXT NOT NULL,
    connected_by     TEXT NOT NULL,
    confirmed_by     TEXT NOT NULL,
    confirmed_at     BIGINT, -- Unix milliseconds
    resource         TEXT NOT NULL,
    access_sealed    BYTEA NOT NULL,
    refresh_sealed   BYTEA,
    scopes           TEXT NOT NULL,
    status           TEXT NOT NULL,
    problem          TEXT NOT NULL,
    problem_at       BIGINT, -- Unix milliseconds
    expires_at       BIGINT, -- Unix milliseconds
    refreshing_until BIGINT NOT NULL,
    rev              TEXT NOT NULL,
    created_at       BIGINT NOT NULL,
    updated_at       BIGINT NOT NULL,
    UNIQUE (connector_id, name)
);

-- Where a shared connection may be used: kind is group (place is the
-- group's name) or everyone (place is ''). Nothing is granted by a kind a
-- version does not know.
CREATE TABLE shared_connection_places (
    connection_id TEXT NOT NULL REFERENCES shared_connections (id) ON DELETE CASCADE,
    kind          TEXT NOT NULL,
    place         TEXT NOT NULL,
    PRIMARY KEY (connection_id, kind, place)
);

-- The shared connection a person chose for their calls to a connector; no
-- row is their own account. The row stays when the connection goes, so their
-- calls stop rather than move to another account.
CREATE TABLE connection_choices (
    connector_id  TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    subject       TEXT NOT NULL,
    connection_id TEXT NOT NULL,
    updated_at    BIGINT NOT NULL,
    PRIMARY KEY (connector_id, subject)
);

-- An admin's sign-in in progress for a shared connection: a sign-in as in
-- connector_oauth_states, with the name and the places (JSON) of the
-- connection it makes, or connection_id, the one it renews. Its own table,
-- so a version that does not know it finds no such sign-in, where it would
-- else store the account as the admin's own.
CREATE TABLE shared_connection_sign_ins (
    state_hash        BYTEA PRIMARY KEY,
    connector_id      TEXT NOT NULL REFERENCES connectors (id) ON DELETE CASCADE,
    connector_binding TEXT NOT NULL,
    person            TEXT NOT NULL,
    verifier_sealed   BYTEA NOT NULL,
    redirect_uri      TEXT NOT NULL,
    issuer            TEXT NOT NULL,
    created_at        BIGINT NOT NULL,
    expires_at        BIGINT NOT NULL,
    name              TEXT NOT NULL,
    places            TEXT NOT NULL,
    connection_id     TEXT NOT NULL
);

-- +goose Down
DROP TABLE shared_connection_sign_ins;
DROP TABLE connection_choices;
DROP TABLE shared_connection_places;
DROP TABLE shared_connections;
