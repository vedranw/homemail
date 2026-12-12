-- +goose Up

-- Full-text search over the stored mail. Every message gets a tsvector, the
-- list of its words as Postgres stores them for searching, and a GIN index
-- over it finds the messages that hold given words without reading them
-- all. Postgres computes the column itself (GENERATED ... STORED), on every
-- INSERT and UPDATE, so the sync does not have to fill it, and messages
-- stored before this migration get it at once.

-- unaccent drops accents: "café" is found by "cafe" and the other
-- way round. It comes with Postgres; a database owner may turn it on.
CREATE EXTENSION IF NOT EXISTS unaccent;

-- mail_fold is how text is compared: lower case, without accents. unaccent
-- is marked STABLE, since its rules file could change, and an index may
-- only use IMMUTABLE functions; this wrapper promises that the rules stay
-- as they are. Naming the dictionary keeps it independent of search_path.
-- +goose StatementBegin
CREATE FUNCTION mail_fold(t text) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE STRICT
    RETURN public.unaccent('public.unaccent'::regdictionary, lower(t));
-- +goose StatementEnd

-- mail_search_document makes the words of a message, weighted so a search
-- can ask for them in one place only: A the subject, B the sender, C the
-- recipients, the body without a weight. In addresses @ . - _ + separate
-- words, so "github" finds notifications@github.com. A message with only an
-- HTML body is searched by its text: style blocks, tags and entities out.
-- Bodies count up to 100 000 characters; a tsvector has a size limit.
-- +goose StatementBegin
CREATE FUNCTION mail_search_document(subject text, from_name text, from_addr text,
                                     recipients text[], text_body text, html_body text)
    RETURNS tsvector
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    RETURN setweight(to_tsvector('simple', mail_fold(subject)), 'A')
        || setweight(to_tsvector('simple', mail_fold(from_name || ' ' || translate(from_addr, '@.-_+', '     '))), 'B')
        || setweight(to_tsvector('simple', mail_fold(translate(array_to_string(recipients, ' '), '@.-_+<>', '       '))), 'C')
        || to_tsvector('simple', mail_fold(left(
               CASE WHEN text_body <> '' THEN text_body
                    ELSE regexp_replace(
                             regexp_replace(
                                 regexp_replace(html_body, '<style[^<]*</style>', ' ', 'gi'),
                                 '<[^>]*>', ' ', 'g'),
                             '&[#a-z0-9]+;', ' ', 'gi')
               END, 100000)));
-- +goose StatementEnd

ALTER TABLE messages ADD COLUMN search tsvector
    GENERATED ALWAYS AS (mail_search_document(subject, from_name, from_addr,
                                              to_addrs || cc_addrs, text_body, html_body)) STORED;

CREATE INDEX messages_search_idx ON messages USING gin (search);

-- +goose Down
DROP INDEX messages_search_idx;
ALTER TABLE messages DROP COLUMN search;
DROP FUNCTION mail_search_document(text, text, text, text[], text, text);
DROP FUNCTION mail_fold(text);
DROP EXTENSION IF EXISTS unaccent;
