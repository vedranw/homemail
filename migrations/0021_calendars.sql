-- +goose Up

-- The calendars an account has at its provider (over CalDAV), copied here
-- as its mail is: the provider's server is the source of truth.
CREATE TABLE calendars (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    account_id BIGINT  NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    url        TEXT    NOT NULL,               -- where the calendar is on the server
    name       TEXT    NOT NULL DEFAULT '',
    color      TEXT    NOT NULL DEFAULT '',    -- #rrggbb, or '' if the server gives none
    read_only  BOOLEAN NOT NULL DEFAULT false, -- such as a calendar of holidays
    -- Both change on the server with every change in the calendar. ctag as it
    -- was before the last complete sync: the same one now means there is
    -- nothing to sync. sync_token says where that sync ended, so the next
    -- asks only for what changed since; '' starts from the beginning.
    ctag       TEXT    NOT NULL DEFAULT '',
    sync_token TEXT    NOT NULL DEFAULT '',
    synced_at  TIMESTAMPTZ,                    -- NULL until the first complete sync
    UNIQUE (account_id, url)
);

-- One row per calendar object: an event, or a repeating one with all its
-- exceptions. (calendar_id, href) identifies it on the server.
CREATE TABLE calendar_events (
    id          BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    calendar_id BIGINT NOT NULL REFERENCES calendars (id) ON DELETE CASCADE,
    href        TEXT   NOT NULL,
    etag        TEXT   NOT NULL DEFAULT '',    -- which version of it this is
    ics         BYTEA  NOT NULL,               -- as the server sent it (iCalendar)
    -- From the beginning of the first occurrence to the end of the last, to
    -- find the events of a month without reading them all. Dates without a
    -- time zone get half a day more on each side. starts_at is NULL for
    -- what could not be read, ends_at also for what repeats forever.
    starts_at   TIMESTAMPTZ,
    ends_at     TIMESTAMPTZ,
    UNIQUE (calendar_id, href)
);
CREATE INDEX calendar_events_start_idx ON calendar_events (calendar_id, starts_at);

-- +goose Down
DROP TABLE calendar_events;
DROP TABLE calendars;
