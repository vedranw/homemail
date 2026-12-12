-- +goose Up

-- What the mail server said of a mailbox (STATUS) when its last complete
-- sync began: the UID the next message would get, how many messages there
-- were, and its HIGHESTMODSEQ, which grows with every change in it. If the
-- server says the same now, nothing changed, and the next sync skips the
-- mailbox: three commands saved, seconds on a slow server. 0 while unknown,
-- and always for servers without HIGHESTMODSEQ (CONDSTORE).
ALTER TABLE mailboxes
    ADD COLUMN seen_uidnext  BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN seen_messages BIGINT NOT NULL DEFAULT 0,
    ADD COLUMN seen_modseq   BIGINT NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE mailboxes
    DROP COLUMN seen_uidnext,
    DROP COLUMN seen_messages,
    DROP COLUMN seen_modseq;
