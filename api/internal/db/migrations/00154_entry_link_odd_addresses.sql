-- +goose Up
-- A save that is still running would write its keys with the old function after
-- the UPDATE below has looked, so saves wait for this migration.
LOCK TABLE entry_links IN SHARE ROW EXCLUSIVE MODE;

-- entry_link_slashes writes path as a browser sends it, with a backslash as a
-- slash, and every run of slashes as one, as redirects.CleanPath does. A path
-- with ".." between slashes, escaped ones included, or with an escaped tab or
-- line break keeps its runs and escapes: where it leads depends on the order in
-- which the front door reads them. "/blog/x/..%0a/../" is "/blog/x/", because
-- the last ".." takes back "..%0a" before the line break is left out. The API
-- reads a key in that order.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entry_link_slashes(path text) RETURNS text
LANGUAGE sql IMMUTABLE AS $$
    SELECT CASE WHEN p ~* '(/|%2f|%5c)(\.|%2e){2}(/|%2f|%5c|$)|%0[9ad]' THEN regexp_replace(p, '^/+', '/')
        ELSE regexp_replace(p, '(/|%2[Ff]|%5[Cc])+', '/', 'g') END
    FROM (SELECT replace(path, '\', '/') AS p) AS sent
$$;
-- +goose StatementEnd

-- Only an address with one of these escapes can have another key.
UPDATE entry_links SET key = entry_link_key(href)
WHERE href ~* '%(0[9ad]|2f|5c)' AND key IS DISTINCT FROM entry_link_key(href);

-- +goose Down
-- The function of 00152 is not put back.
