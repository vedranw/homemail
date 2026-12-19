-- +goose Up

-- The colour of a label (an ordinary mailbox, such as a Gmail label), one
-- of the names the web interface offers: red, orange, yellow, green, teal,
-- blue, purple, pink or gray; '' for none. IMAP has no colours, so it is
-- kept here, and is lost if the label is renamed or deleted elsewhere.
ALTER TABLE mailboxes ADD COLUMN color TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE mailboxes DROP COLUMN color;
