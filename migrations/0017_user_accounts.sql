-- +goose Up

-- Each user has mail of their own: an account belongs to the user who added
-- it, and only they see it. An admin adds and removes users.
ALTER TABLE users
    ADD COLUMN is_admin             BOOLEAN NOT NULL DEFAULT false,
    -- Set for a password an admin made: the user chooses their own at the
    -- next login, before anything else.
    ADD COLUMN must_change_password BOOLEAN NOT NULL DEFAULT false;

-- NULL until there is a user: the account in .env syncs before anyone has
-- logged in. The first user takes such accounts over. Deleting a user
-- deletes their accounts and, through those, their mail.
ALTER TABLE accounts
    ADD COLUMN user_id BIGINT REFERENCES users (id) ON DELETE CASCADE;
CREATE INDEX accounts_user_idx ON accounts (user_id);

-- Until now there was one mailbox for everyone: it is the first user's, who
-- becomes the admin. Other users start without mail.
UPDATE users SET is_admin = true WHERE id = (SELECT min(id) FROM users);
UPDATE accounts SET user_id = (SELECT min(id) FROM users);

-- +goose Down
DROP INDEX accounts_user_idx;
ALTER TABLE accounts DROP COLUMN user_id;
ALTER TABLE users DROP COLUMN must_change_password, DROP COLUMN is_admin;
