-- +goose Up

-- One row per mail account. Kept separate from messages so more accounts
-- (or users) can be added later without changing the message tables.
CREATE TABLE accounts (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    email      TEXT        NOT NULL UNIQUE,
    imap_host  TEXT        NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- One row per IMAP mailbox (INBOX, Sent, ...) and the sync state for it.
-- uidvalidity and last_uid are unsigned 32-bit on the server, which does not
-- fit Postgres INTEGER (signed), so they are BIGINT.
CREATE TABLE mailboxes (
    id             BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id     BIGINT      NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    name           TEXT        NOT NULL,
    uidvalidity    BIGINT      NOT NULL DEFAULT 0,
    last_uid       BIGINT      NOT NULL DEFAULT 0,
    last_synced_at TIMESTAMPTZ,
    UNIQUE (account_id, name)
);

-- One row per message. (mailbox_id, uid) identifies a message on the server
-- and makes saving the same message twice a no-op.
CREATE TABLE messages (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    mailbox_id BIGINT      NOT NULL REFERENCES mailboxes (id) ON DELETE CASCADE,
    uid        BIGINT      NOT NULL,
    message_id TEXT        NOT NULL DEFAULT '',
    from_name  TEXT        NOT NULL DEFAULT '',
    from_addr  TEXT        NOT NULL DEFAULT '',
    to_addrs   TEXT[]      NOT NULL DEFAULT '{}',
    cc_addrs   TEXT[]      NOT NULL DEFAULT '{}',
    subject    TEXT        NOT NULL DEFAULT '',
    sent_at    TIMESTAMPTZ,                      -- NULL if the Date header is missing
    text_body  TEXT        NOT NULL DEFAULT '',
    html_body  TEXT        NOT NULL DEFAULT '',
    flags      TEXT[]      NOT NULL DEFAULT '{}', -- IMAP flags such as \Seen
    size       BIGINT      NOT NULL DEFAULT 0,
    raw        BYTEA       NOT NULL,             -- the original message, for re-parsing and attachments
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (mailbox_id, uid)
);

-- Newest first within a mailbox; messages without a date go last.
CREATE INDEX messages_mailbox_sent_idx ON messages (mailbox_id, sent_at DESC NULLS LAST);

-- Attachment metadata. The data itself stays in messages.raw.
CREATE TABLE attachments (
    id           BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    message_id   BIGINT  NOT NULL REFERENCES messages (id) ON DELETE CASCADE,
    part_index   INTEGER NOT NULL,
    filename     TEXT    NOT NULL DEFAULT '',
    content_type TEXT    NOT NULL DEFAULT '',
    size         BIGINT  NOT NULL DEFAULT 0,
    content_id   TEXT    NOT NULL DEFAULT '',
    inline       BOOLEAN NOT NULL DEFAULT false,
    UNIQUE (message_id, part_index)
);

-- +goose Down
DROP TABLE attachments;
DROP TABLE messages;
DROP TABLE mailboxes;
DROP TABLE accounts;
