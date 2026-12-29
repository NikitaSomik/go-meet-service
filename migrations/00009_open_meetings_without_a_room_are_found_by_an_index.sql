-- +goose Up
CREATE INDEX meetings_open_without_a_room ON meetings (created_at) WHERE status = 'open' AND NOT has_room;

-- +goose Down
DROP INDEX meetings_open_without_a_room;
