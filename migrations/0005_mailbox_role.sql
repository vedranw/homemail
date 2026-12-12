-- +goose Up

-- What a mailbox is for, from the server's special-use attribute: inbox,
-- sent, drafts, trash, junk, all, archive, flagged, important, or '' for an
-- ordinary one. The web interface orders and names mailboxes by it, whatever
-- the server calls them ("[Gmail]/Spam", "Junk E-mail", ...).
ALTER TABLE mailboxes ADD COLUMN role TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE mailboxes DROP COLUMN role;
