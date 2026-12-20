-- +goose Up

-- The senders a user blocked: an address, or without an @ a domain, which
-- stands for everything below it too. Lower case. Their mail that comes
-- into INBOX after that, of any of the user's accounts, goes to Spam.
CREATE TABLE blocked_senders (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    sender     TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, sender)
);

-- +goose Down
DROP TABLE blocked_senders;
