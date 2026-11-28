-- +goose Up

-- Each deleted file checks both foreign keys, including completed sessions.
-- Without these full indexes, a bulk purge repeatedly scans upload_sessions.
CREATE INDEX upload_sessions_file_idx
    ON /* TEMPLATE: schema */upload_sessions (file_id);

CREATE INDEX upload_sessions_parent_user_idx
    ON /* TEMPLATE: schema */upload_sessions (parent_id, user_id);

-- +goose Down

DROP INDEX /* TEMPLATE: schema */upload_sessions_parent_user_idx;
DROP INDEX /* TEMPLATE: schema */upload_sessions_file_idx;
