-- +goose Up
ALTER TABLE meetings
    ADD COLUMN handed_over_at timestamptz,
    ADD CONSTRAINT meetings_handed_over_is_recorded_and_ended CHECK (
        handed_over_at IS NULL OR (recorded AND status = 'ended')
    );
CREATE INDEX meetings_not_handed_over ON meetings (ended_at) WHERE recorded AND status = 'ended' AND handed_over_at IS NULL;
CREATE INDEX recorded_tracks_of_a_meeting ON recorded_tracks (meeting_id);

-- +goose Down
DROP INDEX recorded_tracks_of_a_meeting;
DROP INDEX meetings_not_handed_over;
ALTER TABLE meetings
    DROP CONSTRAINT meetings_handed_over_is_recorded_and_ended,
    DROP COLUMN handed_over_at;
