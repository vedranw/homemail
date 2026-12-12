-- +goose Up

-- Accounts added with add-account (and later in the web interface) keep
-- their server settings here. The account from the configuration (.env)
-- keeps them there: for it these columns hold only what is shown about it,
-- and password is NULL.
ALTER TABLE accounts
    ADD COLUMN name          TEXT    NOT NULL DEFAULT '',     -- shown in the interface, such as "Work"
    ADD COLUMN username      TEXT    NOT NULL DEFAULT '',     -- for logging in; usually the address
    ADD COLUMN imap_port     INTEGER NOT NULL DEFAULT 993,
    ADD COLUMN imap_tls      BOOLEAN NOT NULL DEFAULT true,
    ADD COLUMN smtp_host     TEXT    NOT NULL DEFAULT '',
    ADD COLUMN smtp_port     INTEGER NOT NULL DEFAULT 465,
    ADD COLUMN smtp_security TEXT    NOT NULL DEFAULT 'tls',  -- tls (port 465), starttls (587) or plain
    -- Encrypted with SECRET_KEY (see internal/secret), never stored as
    -- typed; NULL for the account from the configuration.
    ADD COLUMN password      BYTEA;

-- +goose Down
ALTER TABLE accounts
    DROP COLUMN name,
    DROP COLUMN username,
    DROP COLUMN imap_port,
    DROP COLUMN imap_tls,
    DROP COLUMN smtp_host,
    DROP COLUMN smtp_port,
    DROP COLUMN smtp_security,
    DROP COLUMN password;
