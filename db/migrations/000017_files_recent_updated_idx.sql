-- +goose Up

-- Drive-wide Recent listings filter by user, status, and kind, then read the
-- newest rows first. files_list_idx starts with parent_id, so it cannot
-- provide this ordering when no folder is selected.
CREATE INDEX files_recent_updated_idx
    ON /* TEMPLATE: schema */files (user_id, status, kind, updated_at DESC, id)
    WHERE status = 'active';

-- +goose Down

DROP INDEX /* TEMPLATE: schema */files_recent_updated_idx;
