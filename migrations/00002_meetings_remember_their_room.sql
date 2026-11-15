-- +goose Up
ALTER TABLE meetings ADD COLUMN has_room boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE meetings DROP COLUMN has_room;
