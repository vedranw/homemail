-- +goose Up

-- What the mail server says about a message besides its content: its size
-- (RFC822.SIZE) and the moment it arrived there (INTERNALDATE). Together with
-- the Message-ID they recognise a message stored already in another
-- mailbox of the account: Gmail keeps one message in INBOX, All Mail,
-- Important and its labels, and a server's COPY keeps both. The sync then
-- copies the stored one instead of downloading it again. The date is set by
-- the server, not by whoever sent the mail, so a stranger's mail with a
-- borrowed Message-ID cannot pass for another. NULL for messages stored
-- before, which are simply not copied from.
ALTER TABLE messages
    ADD COLUMN server_size BIGINT,
    ADD COLUMN server_date TIMESTAMPTZ;

CREATE INDEX messages_copy_idx ON messages (message_id, server_size)
    WHERE server_size IS NOT NULL;

-- +goose Down
DROP INDEX messages_copy_idx;
ALTER TABLE messages
    DROP COLUMN server_size,
    DROP COLUMN server_date;
