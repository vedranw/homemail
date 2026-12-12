-- +goose Up

-- Logins in progress: one row per browser that logged in. The cookie holds a
-- random token; this table keeps only its SHA-256, so the table alone does
-- not let anyone log in. Deleting a row logs that browser out.
CREATE TABLE sessions (
    token_hash BYTEA       PRIMARY KEY,
    user_id    BIGINT      NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at TIMESTAMPTZ NOT NULL,
    user_agent TEXT        NOT NULL DEFAULT '' -- the browser, to tell logins apart
);

CREATE INDEX sessions_user_idx ON sessions (user_id);

-- +goose Down
DROP TABLE sessions;
