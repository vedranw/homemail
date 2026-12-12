-- +goose Up

-- Message lists are sorted newest first, messages without a date last, and by
-- id when two messages have the same date. Pages continue after the last
-- message shown with a row comparison:
--
--   (COALESCE(sent_at, '-infinity'), id) < (<date of last>, <id of last>)
--
-- COALESCE turns a missing date into the earliest possible time, so it sorts
-- last without NULL special cases. This index has exactly that order, so a
-- page is read straight from the index, however deep into the list it is.
CREATE INDEX messages_mailbox_order_idx
    ON messages (mailbox_id, (COALESCE(sent_at, '-infinity')) DESC, id DESC);

-- The new index covers everything the old one was used for.
DROP INDEX messages_mailbox_sent_idx;

-- +goose Down
CREATE INDEX messages_mailbox_sent_idx ON messages (mailbox_id, sent_at DESC NULLS LAST);
DROP INDEX messages_mailbox_order_idx;
