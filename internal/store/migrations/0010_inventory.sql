-- +goose Up
-- Only the application reads inventory. Unlike cost summaries, snapshots
-- include resource names and ownership data. Keep them out of reporting roles.
CREATE TABLE inventory_snapshots (
    worker text NOT NULL,
    observed_at timestamptz NOT NULL,
    targets jsonb NOT NULL,
    snapshot jsonb NOT NULL,
    PRIMARY KEY (worker, observed_at)
);

-- +goose Down
DROP TABLE inventory_snapshots;
