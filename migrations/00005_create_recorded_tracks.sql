-- +goose Up
CREATE TABLE recorded_tracks (
    id text PRIMARY KEY,
    meeting_id uuid NOT NULL REFERENCES meetings (id),
    user_id bigint NOT NULL,
    status text NOT NULL,
    file_key text,
    file_began_at timestamptz,
    CONSTRAINT recorded_tracks_status_is_known CHECK (status IN ('waiting', 'recording', 'finished', 'failed')),
    CONSTRAINT recorded_tracks_file_is_of_a_finished_track CHECK (
        (status = 'finished') = (file_key IS NOT NULL) AND (status = 'finished') = (file_began_at IS NOT NULL)
    )
);
CREATE INDEX recorded_tracks_unsettled ON recorded_tracks (meeting_id) WHERE status IN ('waiting', 'recording');

-- +goose Down
DROP TABLE recorded_tracks;
