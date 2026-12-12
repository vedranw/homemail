-- +goose Up

-- Web Push: browsers that asked to be told about new mail, also when no page
-- of the interface is open. One per login: logging out, or out on every
-- device, or a login that runs out ends its notifications too.
CREATE TABLE push_subscriptions (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    session_hash BYTEA       NOT NULL UNIQUE REFERENCES sessions (token_hash) ON DELETE CASCADE,
    endpoint     TEXT        NOT NULL UNIQUE, -- the push service's address for this browser
    p256dh       BYTEA       NOT NULL,        -- the browser's public key: pushes are encrypted for it
    auth         BYTEA       NOT NULL,        -- a secret shared with the browser, part of the encryption
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The server's own key pair for Web Push (VAPID): it signs every push, and
-- each subscription is bound to its public half. Only ever one row. Not
-- encrypted with SECRET_KEY: it opens nothing of the mail, and whoever has
-- the database has the subscriptions it would be used on as well.
CREATE TABLE push_key (
    id          BOOLEAN     PRIMARY KEY DEFAULT true CHECK (id),
    private_key BYTEA       NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The highest UID of the mailbox that notifications went out for. NULL
-- until the first look, which only sets it: mail that was there before is
-- never announced.
ALTER TABLE mailboxes ADD COLUMN notified_uid BIGINT;

-- +goose Down
ALTER TABLE mailboxes DROP COLUMN notified_uid;
DROP TABLE push_key;
DROP TABLE push_subscriptions;
