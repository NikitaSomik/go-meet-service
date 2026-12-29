-- +goose Up
CREATE INDEX meetings_of_a_workspace ON meetings (workspace_id, created_at DESC, id DESC);
CREATE INDEX meetings_of_a_workspace_in_a_status ON meetings (workspace_id, status, created_at DESC, id DESC);

-- +goose Down
DROP INDEX meetings_of_a_workspace_in_a_status;
DROP INDEX meetings_of_a_workspace;
