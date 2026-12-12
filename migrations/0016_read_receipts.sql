-- +goose Up

-- Read receipts (RFC 8098). receipt_to is the address a message's sender
-- asks to be told at when it is read (Disposition-Notification-To); '' if
-- the sender does not ask.
ALTER TABLE messages ADD COLUMN receipt_to TEXT NOT NULL DEFAULT '';

-- The receipts that came back for mail this account sent: the original
-- message, by its Message-ID, was shown to reader at read_at. A message to
-- several people can come back from each of them.
CREATE TABLE read_receipts (
    account_id BIGINT      NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    message_id TEXT        NOT NULL,
    reader     TEXT        NOT NULL,
    read_at    TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (account_id, message_id, reader)
);

-- What the user answered when a message asked for a receipt: sent one, or
-- not. By Message-ID, so that the copy of the message in another mailbox
-- (Gmail's All Mail) does not ask again.
CREATE TABLE receipt_answers (
    account_id  BIGINT      NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    message_id  TEXT        NOT NULL,
    sent        BOOLEAN     NOT NULL,
    answered_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, message_id)
);

-- +goose Down
DROP TABLE receipt_answers;
DROP TABLE read_receipts;
ALTER TABLE messages DROP COLUMN receipt_to;
