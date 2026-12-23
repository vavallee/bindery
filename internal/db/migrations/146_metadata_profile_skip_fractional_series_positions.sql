-- +migrate Up

ALTER TABLE metadata_profiles ADD COLUMN skip_fractional_series_positions INTEGER NOT NULL DEFAULT 0;

-- +migrate Down

ALTER TABLE metadata_profiles DROP COLUMN skip_fractional_series_positions;
