-- +goose Up

-- The sync keeps each mailbox's newest messages without gaps: everything
-- from some UID up. A search on the mail server can find an older message
-- below that run. It is stored with from_search set: the search shows it
-- and it opens like any other, but the mailbox's list and counts leave it
-- out until fetching older mail reaches it and it joins the run. The sync
-- still checks it on the server, so a change of its flags or its deletion
-- comes through.
ALTER TABLE messages ADD COLUMN from_search BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE messages DROP COLUMN from_search;
