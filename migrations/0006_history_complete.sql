-- +goose Up

-- true once every message of the mailbox that the server has is stored. The
-- first sync takes only the newest messages; older ones are fetched when
-- someone scrolls to them, until nothing older is left.
ALTER TABLE mailboxes ADD COLUMN history_complete BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE mailboxes DROP COLUMN history_complete;
