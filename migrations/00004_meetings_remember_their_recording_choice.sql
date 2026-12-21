-- +goose Up
ALTER TABLE meetings
    ADD COLUMN recorded boolean NOT NULL DEFAULT false,
    ADD COLUMN language text,
    ADD CONSTRAINT meetings_language_is_known CHECK (language IN ('en', 'de', 'uk')),
    ADD CONSTRAINT meetings_language_is_of_a_recorded_meeting CHECK (language IS NULL OR recorded);

-- +goose Down
ALTER TABLE meetings
    DROP CONSTRAINT meetings_language_is_of_a_recorded_meeting,
    DROP CONSTRAINT meetings_language_is_known,
    DROP COLUMN language,
    DROP COLUMN recorded;
