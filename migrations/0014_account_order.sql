-- +goose Up

-- The order the accounts are shown in, chosen in the web interface: the
-- smallest first. 0 for an account never put in order, which keeps the
-- order from before: the one in .env first, then the others by age. An
-- account added later is put after the others.
ALTER TABLE accounts ADD COLUMN position INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE accounts DROP COLUMN position;
