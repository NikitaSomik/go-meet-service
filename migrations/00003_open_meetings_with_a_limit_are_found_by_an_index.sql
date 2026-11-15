-- +goose Up
CREATE INDEX meetings_open_with_a_limit ON meetings (created_at) WHERE status = 'open' AND minutes_limit IS NOT NULL;

-- +goose Down
DROP INDEX meetings_open_with_a_limit;
