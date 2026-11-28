-- +goose Up

-- Preserve completion retries without retaining session/part history. The
-- original destination authorizes shared-folder retries; the two transfer
-- fields let clients recognize a completed upload when resuming.
CREATE TABLE /* TEMPLATE: schema */upload_completion_receipts (
    upload_id UUID PRIMARY KEY,
    file_id UUID NOT NULL REFERENCES /* TEMPLATE: schema */files(id) ON DELETE CASCADE,
    parent_id UUID,
    part_size BIGINT NOT NULL CHECK (part_size > 0),
    expires_at TIMESTAMPTZ NOT NULL
);

CREATE INDEX upload_completion_receipts_file_idx
    ON /* TEMPLATE: schema */upload_completion_receipts (file_id);

INSERT INTO /* TEMPLATE: schema */upload_completion_receipts
    (upload_id, file_id, parent_id, part_size, expires_at)
SELECT id, file_id, parent_id, part_size, expires_at
FROM /* TEMPLATE: schema */upload_sessions
WHERE state = 'completed' AND file_id IS NOT NULL;

-- Upload parts cascade from sessions. Published file_parts and Telegram
-- messages are deliberately untouched.
DELETE FROM /* TEMPLATE: schema */upload_sessions WHERE state = 'completed';

-- +goose Down

-- Historical transfer metadata cannot be reconstructed on rollback.
DROP TABLE /* TEMPLATE: schema */upload_completion_receipts;
