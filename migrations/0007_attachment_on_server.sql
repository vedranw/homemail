-- +goose Up
-- A large attachment can stay on the mail server when the sync downloads
-- its message (see imap.Client.Fetch). server_part and server_encoding say
-- where it is and how it is encoded there; content holds it, decoded, once
-- someone has opened it.
ALTER TABLE attachments
    ADD COLUMN server_part     TEXT NOT NULL DEFAULT '',
    ADD COLUMN server_encoding TEXT NOT NULL DEFAULT '',
    ADD COLUMN content         BYTEA;

-- +goose Down
ALTER TABLE attachments
    DROP COLUMN server_part,
    DROP COLUMN server_encoding,
    DROP COLUMN content;
