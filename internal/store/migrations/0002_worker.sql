-- +goose Up
-- Connections can be pinned to a named worker (a `finops serve --worker NAME` instance).
-- NULL/empty means the default instance (the master, started without --worker).
ALTER TABLE connections ADD COLUMN worker text;

-- +goose Down
ALTER TABLE connections DROP COLUMN worker;
