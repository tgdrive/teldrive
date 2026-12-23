-- +goose Up

-- UNIQUE (channel_id, message_id) already has an index on the same columns.
DROP INDEX /* TEMPLATE: schema */file_parts_channel_idx;

-- +goose Down

CREATE INDEX file_parts_channel_idx
    ON /* TEMPLATE: schema */file_parts (channel_id, message_id);
