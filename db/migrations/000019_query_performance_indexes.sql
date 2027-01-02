-- +goose Up

-- Maintain per-channel finalized file_parts counts in O(1) so channel rollover
-- checks (CountChannelStoredMessages / CountChannelReferences) never scan
-- hundreds of thousands of file_parts rows on every uploaded part.
CREATE TABLE /* TEMPLATE: schema */channel_part_counts (
    channel_id BIGINT PRIMARY KEY,
    part_count BIGINT NOT NULL DEFAULT 0,
    CONSTRAINT channel_part_counts_nonnegative CHECK (part_count >= 0)
);

INSERT INTO /* TEMPLATE: schema */channel_part_counts (channel_id, part_count)
SELECT channel_id, count(*)::bigint
FROM /* TEMPLATE: schema */file_parts
GROUP BY channel_id;

-- Maintain per-(user, channel) active part counts and stored bytes in O(1) so
-- ListStorageChannelStatistics never performs a full hash join of file_parts x files.
CREATE TABLE /* TEMPLATE: schema */user_channel_storage_stats (
    user_id BIGINT NOT NULL,
    channel_id BIGINT NOT NULL,
    part_count BIGINT NOT NULL DEFAULT 0,
    stored_bytes BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, channel_id),
    CONSTRAINT user_channel_storage_stats_nonnegative CHECK (part_count >= 0 AND stored_bytes >= 0)
);

INSERT INTO /* TEMPLATE: schema */user_channel_storage_stats (user_id, channel_id, part_count, stored_bytes)
SELECT f.user_id, fp.channel_id, count(*)::bigint, COALESCE(sum(fp.stored_size), 0)::bigint
FROM /* TEMPLATE: schema */file_parts fp
JOIN /* TEMPLATE: schema */files f ON f.id = fp.file_id
WHERE f.status = 'active'
GROUP BY f.user_id, fp.channel_id;

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_insert() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO /* TEMPLATE: schema */channel_part_counts (channel_id, part_count)
    SELECT channel_id, count(*)::bigint
    FROM inserted
    GROUP BY channel_id
    ON CONFLICT (channel_id) DO UPDATE
    SET part_count = /* TEMPLATE: schema */channel_part_counts.part_count + EXCLUDED.part_count;

    INSERT INTO /* TEMPLATE: schema */user_channel_storage_stats (user_id, channel_id, part_count, stored_bytes)
    SELECT f.user_id, ins.channel_id, count(*)::bigint, COALESCE(sum(ins.stored_size), 0)::bigint
    FROM inserted ins
    JOIN /* TEMPLATE: schema */files f ON f.id = ins.file_id
    WHERE f.status = 'active'
    GROUP BY f.user_id, ins.channel_id
    ON CONFLICT (user_id, channel_id) DO UPDATE
    SET part_count = /* TEMPLATE: schema */user_channel_storage_stats.part_count + EXCLUDED.part_count,
        stored_bytes = /* TEMPLATE: schema */user_channel_storage_stats.stored_bytes + EXCLUDED.stored_bytes;

    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_delete() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    WITH deltas AS (
        SELECT channel_id, count(*)::bigint AS delta
        FROM deleted
        GROUP BY channel_id
    )
    UPDATE /* TEMPLATE: schema */channel_part_counts cpc
    SET part_count = GREATEST(cpc.part_count - d.delta, 0)
    FROM deltas d
    WHERE cpc.channel_id = d.channel_id;

    -- Note: when DELETE FROM files cascades to file_parts, the parent files row
    -- is already deleted and accounted for by sync_user_channel_stats_file_delete.
    WITH user_deltas AS (
        SELECT f.user_id, del.channel_id, count(*)::bigint AS part_delta, COALESCE(sum(del.stored_size), 0)::bigint AS bytes_delta
        FROM deleted del
        JOIN /* TEMPLATE: schema */files f ON f.id = del.file_id
        WHERE f.status = 'active'
        GROUP BY f.user_id, del.channel_id
    )
    UPDATE /* TEMPLATE: schema */user_channel_storage_stats ucs
    SET part_count = GREATEST(ucs.part_count - d.part_delta, 0),
        stored_bytes = GREATEST(ucs.stored_bytes - d.bytes_delta, 0)
    FROM user_deltas d
    WHERE ucs.user_id = d.user_id
      AND ucs.channel_id = d.channel_id;

    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO /* TEMPLATE: schema */channel_part_counts (channel_id, part_count)
    SELECT DISTINCT channel_id, 0
    FROM inserted
    ON CONFLICT (channel_id) DO NOTHING;

    WITH combined AS (
        SELECT channel_id, sum(delta)::bigint AS delta
        FROM (
            SELECT channel_id, -count(*)::bigint AS delta FROM deleted GROUP BY channel_id
            UNION ALL
            SELECT channel_id, count(*)::bigint AS delta FROM inserted GROUP BY channel_id
        ) raw_deltas
        GROUP BY channel_id
        HAVING sum(delta) <> 0
    )
    UPDATE /* TEMPLATE: schema */channel_part_counts cpc
    SET part_count = GREATEST(cpc.part_count + c.delta, 0)
    FROM combined c
    WHERE cpc.channel_id = c.channel_id;

    INSERT INTO /* TEMPLATE: schema */user_channel_storage_stats (user_id, channel_id, part_count, stored_bytes)
    SELECT DISTINCT f.user_id, ins.channel_id, 0, 0
    FROM inserted ins
    JOIN /* TEMPLATE: schema */files f ON f.id = ins.file_id
    WHERE f.status = 'active'
    ON CONFLICT (user_id, channel_id) DO NOTHING;

    WITH combined_user AS (
        SELECT user_id, channel_id, sum(part_delta)::bigint AS part_delta, sum(bytes_delta)::bigint AS bytes_delta
        FROM (
            SELECT f.user_id, del.channel_id, -count(*)::bigint AS part_delta, -COALESCE(sum(del.stored_size), 0)::bigint AS bytes_delta
            FROM deleted del
            JOIN /* TEMPLATE: schema */files f ON f.id = del.file_id
            WHERE f.status = 'active'
            GROUP BY f.user_id, del.channel_id
            UNION ALL
            SELECT f.user_id, ins.channel_id, count(*)::bigint AS part_delta, COALESCE(sum(ins.stored_size), 0)::bigint AS bytes_delta
            FROM inserted ins
            JOIN /* TEMPLATE: schema */files f ON f.id = ins.file_id
            WHERE f.status = 'active'
            GROUP BY f.user_id, ins.channel_id
        ) raw_user_deltas
        GROUP BY user_id, channel_id
        HAVING sum(part_delta) <> 0 OR sum(bytes_delta) <> 0
    )
    UPDATE /* TEMPLATE: schema */user_channel_storage_stats ucs
    SET part_count = GREATEST(ucs.part_count + c.part_delta, 0),
        stored_bytes = GREATEST(ucs.stored_bytes + c.bytes_delta, 0)
    FROM combined_user c
    WHERE ucs.user_id = c.user_id
      AND ucs.channel_id = c.channel_id;

    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_truncate() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    DELETE FROM /* TEMPLATE: schema */channel_part_counts;
    DELETE FROM /* TEMPLATE: schema */user_channel_storage_stats;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_user_channel_stats_file_status() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    DECLARE
        sign BIGINT := CASE WHEN NEW.status = 'active' THEN 1 ELSE -1 END;
    BEGIN
        INSERT INTO /* TEMPLATE: schema */user_channel_storage_stats (user_id, channel_id, part_count, stored_bytes)
        SELECT DISTINCT NEW.user_id, fp.channel_id, 0, 0
        FROM /* TEMPLATE: schema */file_parts fp
        WHERE fp.file_id = NEW.id
        ON CONFLICT (user_id, channel_id) DO NOTHING;

        WITH deltas AS (
            SELECT
                fp.channel_id,
                (count(*) * sign)::bigint AS part_delta,
                (COALESCE(sum(fp.stored_size), 0) * sign)::bigint AS bytes_delta
            FROM /* TEMPLATE: schema */file_parts fp
            WHERE fp.file_id = NEW.id
            GROUP BY fp.channel_id
        )
        UPDATE /* TEMPLATE: schema */user_channel_storage_stats ucs
        SET part_count = GREATEST(ucs.part_count + d.part_delta, 0),
            stored_bytes = GREATEST(ucs.stored_bytes + d.bytes_delta, 0)
        FROM deltas d
        WHERE ucs.user_id = NEW.user_id
          AND ucs.channel_id = d.channel_id;
    END;

    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_user_channel_stats_file_delete() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    WITH deltas AS (
        SELECT fp.channel_id, count(*)::bigint AS part_delta, COALESCE(sum(fp.stored_size), 0)::bigint AS bytes_delta
        FROM /* TEMPLATE: schema */file_parts fp
        WHERE fp.file_id = OLD.id
        GROUP BY fp.channel_id
    )
    UPDATE /* TEMPLATE: schema */user_channel_storage_stats ucs
    SET part_count = GREATEST(ucs.part_count - d.part_delta, 0),
        stored_bytes = GREATEST(ucs.stored_bytes - d.bytes_delta, 0)
    FROM deltas d
    WHERE ucs.user_id = OLD.user_id
      AND ucs.channel_id = d.channel_id;

    RETURN OLD;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER file_parts_sync_channel_counts_insert
AFTER INSERT ON /* TEMPLATE: schema */file_parts
REFERENCING NEW TABLE AS inserted
FOR EACH STATEMENT EXECUTE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_insert();

CREATE TRIGGER file_parts_sync_channel_counts_delete
AFTER DELETE ON /* TEMPLATE: schema */file_parts
REFERENCING OLD TABLE AS deleted
FOR EACH STATEMENT EXECUTE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_delete();

CREATE TRIGGER file_parts_sync_channel_counts_update
AFTER UPDATE ON /* TEMPLATE: schema */file_parts
REFERENCING OLD TABLE AS deleted NEW TABLE AS inserted
FOR EACH STATEMENT EXECUTE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_update();

CREATE TRIGGER file_parts_sync_channel_counts_truncate
AFTER TRUNCATE ON /* TEMPLATE: schema */file_parts
FOR EACH STATEMENT EXECUTE FUNCTION /* TEMPLATE: schema */sync_channel_part_counts_truncate();

CREATE TRIGGER files_sync_user_channel_stats_status
AFTER UPDATE OF status ON /* TEMPLATE: schema */files
FOR EACH ROW
WHEN (OLD.kind = 'file' AND (OLD.status = 'active') IS DISTINCT FROM (NEW.status = 'active'))
EXECUTE FUNCTION /* TEMPLATE: schema */sync_user_channel_stats_file_status();

CREATE TRIGGER files_sync_user_channel_stats_delete
BEFORE DELETE ON /* TEMPLATE: schema */files
FOR EACH ROW
WHEN (OLD.kind = 'file' AND OLD.status = 'active')
EXECUTE FUNCTION /* TEMPLATE: schema */sync_user_channel_stats_file_delete();

-- Immutable category classifier so PostgreSQL can maintain an expression index
-- and planner statistics for category filtering and ListFileCategoryStatistics.
-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */file_category(
    kind /* TEMPLATE: schema */file_kind,
    mime_type TEXT,
    name TEXT
) RETURNS TEXT
LANGUAGE plpgsql
IMMUTABLE
PARALLEL SAFE
AS $$
BEGIN
    RETURN CASE
        WHEN kind = 'folder' THEN 'other'
        WHEN lower(COALESCE(mime_type, '')) LIKE 'image/%' THEN 'image'
        WHEN lower(COALESCE(mime_type, '')) LIKE 'audio/%' THEN 'audio'
        WHEN lower(COALESCE(mime_type, '')) LIKE 'video/%' THEN 'video'
        WHEN lower(COALESCE(mime_type, '')) LIKE 'text/%'
          OR lower(COALESCE(mime_type, '')) IN (
            'application/pdf', 'application/json', 'application/xml',
            'application/msword', 'application/rtf',
            'application/vnd.ms-excel', 'application/vnd.ms-powerpoint',
            'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
            'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
            'application/vnd.openxmlformats-officedocument.presentationml.presentation'
          ) THEN 'document'
        WHEN lower(COALESCE(mime_type, '')) IN (
            'application/zip', 'application/x-rar-compressed', 'application/x-7z-compressed',
            'application/x-tar', 'application/gzip', 'application/x-bzip2', 'application/x-xz'
          ) OR lower(name) ~ '\.(zip|rar|7z|tar|gz|tgz|bz2|xz)$' THEN 'archive'
        ELSE 'other'
    END;
END;
$$;
-- +goose StatementEnd

-- Maintain per-(user, category) active file counts and logical bytes in O(1) so
-- ListFileCategoryStatistics, GetStorageDashboardTotals, and GetDriveStatistics
-- never scan or sort millions of files rows.
CREATE TABLE /* TEMPLATE: schema */user_category_stats (
    user_id BIGINT NOT NULL,
    category TEXT NOT NULL,
    total_files BIGINT NOT NULL DEFAULT 0,
    total_size BIGINT NOT NULL DEFAULT 0,
    PRIMARY KEY (user_id, category),
    CONSTRAINT user_category_stats_nonnegative CHECK (total_files >= 0 AND total_size >= 0)
);

INSERT INTO /* TEMPLATE: schema */user_category_stats (user_id, category, total_files, total_size)
SELECT
    user_id,
    /* TEMPLATE: schema */file_category(kind, mime_type, name),
    count(*)::bigint,
    COALESCE(sum(size), 0)::bigint
FROM /* TEMPLATE: schema */files
WHERE kind = 'file'
  AND status = 'active'
GROUP BY user_id, 2;

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_insert() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    INSERT INTO /* TEMPLATE: schema */user_category_stats (user_id, category, total_files, total_size)
    SELECT
        user_id,
        /* TEMPLATE: schema */file_category(kind, mime_type, name),
        count(*)::bigint,
        COALESCE(sum(size), 0)::bigint
    FROM inserted
    WHERE kind = 'file'
      AND status = 'active'
    GROUP BY user_id, 2
    ON CONFLICT (user_id, category) DO UPDATE
    SET total_files = /* TEMPLATE: schema */user_category_stats.total_files + EXCLUDED.total_files,
        total_size = /* TEMPLATE: schema */user_category_stats.total_size + EXCLUDED.total_size;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_delete() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    WITH deltas AS (
        SELECT
            user_id,
            /* TEMPLATE: schema */file_category(kind, mime_type, name) AS category,
            count(*)::bigint AS files_delta,
            COALESCE(sum(size), 0)::bigint AS size_delta
        FROM deleted
        WHERE kind = 'file'
          AND status = 'active'
        GROUP BY user_id, 2
    )
    UPDATE /* TEMPLATE: schema */user_category_stats ucs
    SET total_files = GREATEST(ucs.total_files - d.files_delta, 0),
        total_size = GREATEST(ucs.total_size - d.size_delta, 0)
    FROM deltas d
    WHERE ucs.user_id = d.user_id
      AND ucs.category = d.category;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_update() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    old_active BOOLEAN := (OLD.kind = 'file' AND OLD.status = 'active');
    new_active BOOLEAN := (NEW.kind = 'file' AND NEW.status = 'active');
    old_cat TEXT;
    new_cat TEXT;
BEGIN
    IF NOT old_active AND NOT new_active THEN
        RETURN NULL;
    END IF;

    IF old_active THEN
        old_cat := /* TEMPLATE: schema */file_category(OLD.kind, OLD.mime_type, OLD.name);
        UPDATE /* TEMPLATE: schema */user_category_stats
        SET total_files = GREATEST(total_files - 1, 0),
            total_size = GREATEST(total_size - COALESCE(OLD.size, 0), 0)
        WHERE user_id = OLD.user_id
          AND category = old_cat;
    END IF;

    IF new_active THEN
        new_cat := /* TEMPLATE: schema */file_category(NEW.kind, NEW.mime_type, NEW.name);
        INSERT INTO /* TEMPLATE: schema */user_category_stats (user_id, category, total_files, total_size)
        VALUES (NEW.user_id, new_cat, 1, COALESCE(NEW.size, 0))
        ON CONFLICT (user_id, category) DO UPDATE
        SET total_files = /* TEMPLATE: schema */user_category_stats.total_files + 1,
            total_size = /* TEMPLATE: schema */user_category_stats.total_size + EXCLUDED.total_size;
    END IF;

    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_truncate() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
    DELETE FROM /* TEMPLATE: schema */user_category_stats;
    RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER files_sync_user_category_stats_insert
AFTER INSERT ON /* TEMPLATE: schema */files
REFERENCING NEW TABLE AS inserted
FOR EACH STATEMENT EXECUTE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_insert();

CREATE TRIGGER files_sync_user_category_stats_delete
AFTER DELETE ON /* TEMPLATE: schema */files
REFERENCING OLD TABLE AS deleted
FOR EACH STATEMENT EXECUTE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_delete();

CREATE TRIGGER files_sync_user_category_stats_update
AFTER UPDATE ON /* TEMPLATE: schema */files
FOR EACH ROW
WHEN (
    (OLD.kind = 'file' OR NEW.kind = 'file')
    AND (
        OLD.status IS DISTINCT FROM NEW.status
        OR OLD.size IS DISTINCT FROM NEW.size
        OR OLD.mime_type IS DISTINCT FROM NEW.mime_type
        OR OLD.name IS DISTINCT FROM NEW.name
        OR OLD.user_id IS DISTINCT FROM NEW.user_id
        OR OLD.kind IS DISTINCT FROM NEW.kind
    )
)
EXECUTE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_update();

CREATE TRIGGER files_sync_user_category_stats_truncate
AFTER TRUNCATE ON /* TEMPLATE: schema */files
FOR EACH STATEMENT EXECUTE FUNCTION /* TEMPLATE: schema */sync_user_category_stats_truncate();

-- Replace files_list_idx (which indexed kind ASC instead of folders-first and
-- mixed root/child rows) with targeted partial indexes matching active folder
-- listings with zero sort.
DROP INDEX /* TEMPLATE: schema */files_list_idx;

CREATE INDEX files_active_child_list_idx
    ON /* TEMPLATE: schema */files (user_id, parent_id, (kind <> 'folder'), name COLLATE /* TEMPLATE: schema */natural_name, id)
    WHERE status = 'active' AND parent_id IS NOT NULL;

CREATE INDEX files_active_root_list_idx
    ON /* TEMPLATE: schema */files (user_id, (kind <> 'folder'), name COLLATE /* TEMPLATE: schema */natural_name, id)
    WHERE status = 'active' AND parent_id IS NULL;

-- Align files_recent_updated_idx tie-breaking to id DESC and drop redundant status key column.
DROP INDEX /* TEMPLATE: schema */files_recent_updated_idx;
CREATE INDEX files_recent_updated_idx
    ON /* TEMPLATE: schema */files (user_id, kind, updated_at DESC, id DESC)
    WHERE status = 'active';

-- Expression index for category-filtered drive listings.
CREATE INDEX files_user_category_updated_idx
    ON /* TEMPLATE: schema */files (
        user_id,
        /* TEMPLATE: schema */file_category(kind, mime_type, name),
        updated_at DESC,
        id DESC
    )
    WHERE kind = 'file' AND status = 'active';

-- Partial indexes for background cleanup jobs and user trash operations.
CREATE INDEX files_deletion_pending_idx
    ON /* TEMPLATE: schema */files (updated_at, id)
    WHERE status = 'deletion_pending';

CREATE INDEX files_trashed_deleted_at_idx
    ON /* TEMPLATE: schema */files (deleted_at, id)
    WHERE status = 'trashed';

CREATE INDEX files_user_trashed_idx
    ON /* TEMPLATE: schema */files (user_id, id)
    INCLUDE (kind, size)
    WHERE status = 'trashed';

-- Covering/partial indexes for storage growth, drive stats, recursive folder walks, and folder-size rollups.
CREATE INDEX files_user_active_created_idx
    ON /* TEMPLATE: schema */files (user_id, created_at) INCLUDE (size)
    WHERE kind = 'file' AND status = 'active';

CREATE INDEX files_folders_parent_idx
    ON /* TEMPLATE: schema */files (user_id, parent_id, id)
    INCLUDE (status)
    WHERE kind = 'folder';

CREATE INDEX files_folders_id_parent_idx
    ON /* TEMPLATE: schema */files (id)
    INCLUDE (parent_id)
    WHERE kind = 'folder';

-- Partial indexes for upload resume/cleanup, share listings, and part-size backfill.
CREATE INDEX upload_sessions_open_resumable_idx
    ON /* TEMPLATE: schema */upload_sessions (user_id, name)
    WHERE state = 'open';

CREATE INDEX upload_sessions_pending_cleanup_idx
    ON /* TEMPLATE: schema */upload_sessions (updated_at, id)
    WHERE state IN ('aborted', 'expired');

CREATE INDEX file_access_grants_grantee_updated_idx
    ON /* TEMPLATE: schema */file_access_grants (grantee_id, updated_at DESC, id DESC)
    WHERE revoked_at IS NULL;

CREATE INDEX file_parts_missing_size_idx
    ON /* TEMPLATE: schema */file_parts (channel_id, file_id, part_no)
    WHERE plain_size IS NULL OR stored_size IS NULL;

-- Skip emitting user_events when RollupFolderSizes only updates a folder's cached size.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION /* TEMPLATE: schema */emit_file_event() RETURNS trigger
LANGUAGE plpgsql
AS $$
DECLARE
    row_value RECORD;
    event_name TEXT;
BEGIN
    IF TG_OP = 'DELETE' THEN
        row_value := OLD;
        event_name := 'file.purged';
    ELSIF TG_OP = 'INSERT' THEN
        row_value := NEW;
        event_name := 'file.created';
    ELSE
        row_value := NEW;
        IF ROW(
            OLD.parent_id, OLD.name, OLD.kind, OLD.mime_type, OLD.size,
            OLD.hash_algorithm, OLD.hash_value, OLD.encryption,
            OLD.encryption_key_version, OLD.status, OLD.mod_time, OLD.generation,
            OLD.deleted_at
        ) IS NOT DISTINCT FROM ROW(
            NEW.parent_id, NEW.name, NEW.kind, NEW.mime_type, NEW.size,
            NEW.hash_algorithm, NEW.hash_value, NEW.encryption,
            NEW.encryption_key_version, NEW.status, NEW.mod_time, NEW.generation,
            NEW.deleted_at
        ) THEN
            RETURN NEW;
        END IF;

        IF OLD.kind = 'folder' AND NEW.kind = 'folder' AND ROW(
            OLD.parent_id, OLD.name, OLD.mime_type,
            OLD.hash_algorithm, OLD.hash_value, OLD.encryption,
            OLD.encryption_key_version, OLD.status, OLD.mod_time, OLD.generation,
            OLD.deleted_at
        ) IS NOT DISTINCT FROM ROW(
            NEW.parent_id, NEW.name, NEW.mime_type,
            NEW.hash_algorithm, NEW.hash_value, NEW.encryption,
            NEW.encryption_key_version, NEW.status, NEW.mod_time, NEW.generation,
            NEW.deleted_at
        ) THEN
            RETURN NEW;
        END IF;

        event_name := CASE
            WHEN OLD.status IS DISTINCT FROM NEW.status AND NEW.status = 'trashed' THEN 'file.trashed'
            WHEN OLD.status IS DISTINCT FROM NEW.status AND NEW.status = 'deletion_pending' THEN 'file.deletion_pending'
            WHEN OLD.status IS DISTINCT FROM NEW.status AND NEW.status = 'active' THEN 'file.restored'
            ELSE 'file.updated'
        END;
    END IF;

    EXECUTE format(
        'INSERT INTO %I.user_events (
             user_id, event_type, resource_type, resource_id, generation, payload
         ) VALUES ($1, $2, $3, $4, $5, $6)',
        TG_TABLE_SCHEMA
    ) USING
        row_value.user_id,
        event_name,
        'file',
        row_value.id::text,
        row_value.generation,
        jsonb_strip_nulls(jsonb_build_object(
            'parentId', row_value.parent_id,
            'name', row_value.name,
            'kind', row_value.kind,
            'status', row_value.status
        ));

    RETURN NULL;
END;
$$;
-- +goose StatementEnd

-- +goose Down

DROP INDEX IF EXISTS /* TEMPLATE: schema */file_parts_missing_size_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */file_access_grants_grantee_updated_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */upload_sessions_pending_cleanup_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */upload_sessions_open_resumable_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_folders_id_parent_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_folders_parent_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_user_active_created_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_user_trashed_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_trashed_deleted_at_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_deletion_pending_idx;
DROP TRIGGER IF EXISTS files_sync_user_category_stats_truncate ON /* TEMPLATE: schema */files;
DROP TRIGGER IF EXISTS files_sync_user_category_stats_update ON /* TEMPLATE: schema */files;
DROP TRIGGER IF EXISTS files_sync_user_category_stats_delete ON /* TEMPLATE: schema */files;
DROP TRIGGER IF EXISTS files_sync_user_category_stats_insert ON /* TEMPLATE: schema */files;
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_user_category_stats_truncate();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_user_category_stats_update();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_user_category_stats_delete();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_user_category_stats_insert();
DROP TABLE IF EXISTS /* TEMPLATE: schema */user_category_stats;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_user_category_updated_idx;
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */file_category(/* TEMPLATE: schema */file_kind, TEXT, TEXT);

DROP INDEX IF EXISTS /* TEMPLATE: schema */files_recent_updated_idx;
CREATE INDEX files_recent_updated_idx
    ON /* TEMPLATE: schema */files (user_id, status, kind, updated_at DESC, id)
    WHERE status = 'active';

DROP INDEX IF EXISTS /* TEMPLATE: schema */files_active_root_list_idx;
DROP INDEX IF EXISTS /* TEMPLATE: schema */files_active_child_list_idx;
CREATE INDEX files_list_idx
    ON /* TEMPLATE: schema */files (user_id, parent_id, status, kind, name COLLATE /* TEMPLATE: schema */natural_name, id);

DROP TRIGGER IF EXISTS files_sync_user_channel_stats_delete ON /* TEMPLATE: schema */files;
DROP TRIGGER IF EXISTS files_sync_user_channel_stats_status ON /* TEMPLATE: schema */files;
DROP TRIGGER IF EXISTS file_parts_sync_channel_counts_truncate ON /* TEMPLATE: schema */file_parts;
DROP TRIGGER IF EXISTS file_parts_sync_channel_counts_update ON /* TEMPLATE: schema */file_parts;
DROP TRIGGER IF EXISTS file_parts_sync_channel_counts_delete ON /* TEMPLATE: schema */file_parts;
DROP TRIGGER IF EXISTS file_parts_sync_channel_counts_insert ON /* TEMPLATE: schema */file_parts;
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_user_channel_stats_file_delete();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_user_channel_stats_file_status();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_channel_part_counts_truncate();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_channel_part_counts_update();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_channel_part_counts_delete();
DROP FUNCTION IF EXISTS /* TEMPLATE: schema */sync_channel_part_counts_insert();
DROP TABLE IF EXISTS /* TEMPLATE: schema */user_channel_storage_stats;
DROP TABLE IF EXISTS /* TEMPLATE: schema */channel_part_counts;
