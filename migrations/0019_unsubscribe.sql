-- +goose Up

-- Whether the unsubscribe link of a newsletter is a one-click one (RFC 8058,
-- List-Unsubscribe-Post): the server then asks the sender itself, with a
-- POST, instead of the browser opening the link, which does nothing there.
ALTER TABLE stats_messages ADD COLUMN unsubscribe_post BOOLEAN NOT NULL DEFAULT false;

-- Issues counted before did not keep that. Forgetting them makes the next
-- count read their headers again, those still on the mail server.
DELETE FROM stats_messages WHERE unsubscribe <> '';

-- The newsletters the user unsubscribed from here, so that the start page
-- says so while their last issues are still counted.
CREATE TABLE unsubscribes (
    account_id BIGINT      NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    newsletter TEXT        NOT NULL,             -- its List-Id, or the sender's address without one
    how        TEXT        NOT NULL,             -- one_click or mail
    at         TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (account_id, newsletter)
);

-- +goose Down
DROP TABLE unsubscribes;
ALTER TABLE stats_messages DROP COLUMN unsubscribe_post;
