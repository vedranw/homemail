-- +goose Up

-- What the start page counts: one row per message that arrived in the last
-- days, read from a few fields of its header (a few hundred bytes) instead
-- of the whole message. A row stays after the message is moved or deleted
-- on the server: the counts are about what arrived, not about what is left.
CREATE TABLE stats_messages (
    mailbox_id  BIGINT      NOT NULL REFERENCES mailboxes (id) ON DELETE CASCADE,
    uid         BIGINT      NOT NULL,
    received_at TIMESTAMPTZ NOT NULL,             -- when the server got it (INTERNALDATE)
    message_id  TEXT        NOT NULL DEFAULT '',  -- to count a message in two mailboxes once
    kind        TEXT        NOT NULL,             -- person, newsletter, automated, spam or sent
    from_name   TEXT        NOT NULL DEFAULT '',
    from_addr   TEXT        NOT NULL DEFAULT '',  -- lower case
    from_domain TEXT        NOT NULL DEFAULT '',  -- the part a company registers: news.shop.com is shop.com
    list_id     TEXT        NOT NULL DEFAULT '',  -- List-Id, which names a newsletter
    unsubscribe TEXT        NOT NULL DEFAULT '',  -- a link from List-Unsubscribe
    seen        BOOLEAN     NOT NULL DEFAULT false,
    PRIMARY KEY (mailbox_id, uid)
);

CREATE INDEX stats_messages_received_idx ON stats_messages (received_at);

-- How far back stats_messages holds every message of the mailbox, and under
-- which UIDVALIDITY its UIDs were read. stats_since is NULL until the first
-- count; stats_counted_at is when the server was last asked.
ALTER TABLE mailboxes
    ADD COLUMN stats_uidvalidity BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN stats_since       TIMESTAMPTZ,
    ADD COLUMN stats_counted_at  TIMESTAMPTZ;

-- +goose Down
ALTER TABLE mailboxes
    DROP COLUMN stats_uidvalidity,
    DROP COLUMN stats_since,
    DROP COLUMN stats_counted_at;
DROP TABLE stats_messages;
