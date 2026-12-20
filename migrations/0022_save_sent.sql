-- +goose Up
-- Whether HomeMail puts a copy of each message sent from the account into
-- its Sent mailbox. NULL: as the provider needs, which is yes unless the
-- mail server does it itself, as Gmail does (accounts.Account.SavesSent).
ALTER TABLE accounts ADD COLUMN save_sent BOOLEAN;

-- +goose Down
ALTER TABLE accounts DROP COLUMN save_sent;
