-- +goose Up
-- Ongoing anomalies used to be stored as ending in the year 1, which hid them from the dashboards.
UPDATE anomalies SET end_day = NULL WHERE end_day < '1970-01-01';
UPDATE anomalies SET start_day = NULL WHERE start_day < '1970-01-01';

-- +goose Down
SELECT 1;
