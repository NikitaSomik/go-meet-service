-- +goose Up
CREATE TABLE meetings (
    id uuid PRIMARY KEY,
    workspace_id uuid NOT NULL,
    creator_id bigint NOT NULL,
    status text NOT NULL,
    participants_limit integer,
    minutes_limit integer,
    created_at timestamptz NOT NULL,
    ended_at timestamptz,
    CONSTRAINT meetings_status_is_known CHECK (status IN ('open', 'ended')),
    CONSTRAINT meetings_limits_come_together CHECK ((participants_limit IS NULL) = (minutes_limit IS NULL)),
    CONSTRAINT meetings_limits_are_positive CHECK (participants_limit > 0 AND minutes_limit > 0),
    CONSTRAINT meetings_ended_at_is_of_an_ended_meeting CHECK ((status = 'ended') = (ended_at IS NOT NULL))
);

-- +goose Down
DROP TABLE meetings;
