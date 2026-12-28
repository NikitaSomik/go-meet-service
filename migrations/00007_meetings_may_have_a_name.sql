-- +goose Up
ALTER TABLE meetings
    ADD COLUMN name text,
    ADD CONSTRAINT meetings_name_is_not_empty_or_too_long CHECK (char_length(name) BETWEEN 1 AND 200);

-- +goose Down
ALTER TABLE meetings
    DROP CONSTRAINT meetings_name_is_not_empty_or_too_long,
    DROP COLUMN name;
