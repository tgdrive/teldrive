-- name: GetStorageDashboard :one
WITH category_stats AS (
    SELECT
        ucs.category,
        ucs.total_files,
        ucs.total_size
    FROM /* TEMPLATE: schema */user_category_stats ucs
    WHERE ucs.user_id = sqlc.arg(user_id)
), active_totals AS (
    SELECT
        COALESCE(sum(cs.total_size), 0)::bigint AS logical_bytes,
        COALESCE(sum(cs.total_files), 0)::bigint AS active_files
    FROM category_stats cs
), trashed_files AS (
    SELECT
        f.id,
        f.kind,
        f.size
    FROM /* TEMPLATE: schema */files f
    WHERE f.user_id = sqlc.arg(user_id)
      AND f.status = 'trashed'
), trashed_summary AS (
    SELECT
        count(*) FILTER (WHERE tf.kind = 'file')::bigint AS trashed_files,
        COALESCE(sum(tf.size) FILTER (WHERE tf.kind = 'file'), 0)::bigint AS trash_bytes
    FROM trashed_files tf
), stale_sessions AS (
    SELECT us.id
    FROM /* TEMPLATE: schema */upload_sessions us
    WHERE us.user_id = sqlc.arg(user_id)
      AND us.state IN ('open', 'completing')
      AND us.expires_at <= now()
), days AS (
    SELECT generate_series(
        date_trunc('day', now()) - interval '89 days',
        date_trunc('day', now()),
        interval '1 day'
    )::date AS day
), daily_growth AS (
    SELECT
        f.created_at::date AS day,
        COALESCE(sum(f.size), 0)::bigint AS bytes
    FROM /* TEMPLATE: schema */files f
    WHERE f.user_id = sqlc.arg(user_id)
      AND f.kind = 'file'
      AND f.status = 'active'
      AND f.created_at >= (date_trunc('day', now()) - interval '89 days')
    GROUP BY 1
), growth_baseline AS (
    SELECT (
        active_totals.logical_bytes - COALESCE((SELECT sum(dg.bytes) FROM daily_growth dg), 0)
    )::bigint AS bytes
    FROM active_totals
), growth_points AS (
    SELECT
        days.day,
        COALESCE(dg.bytes, 0)::bigint AS added_bytes,
        (
            growth_baseline.bytes + sum(COALESCE(dg.bytes, 0)) OVER (ORDER BY days.day)
        )::bigint AS logical_bytes
    FROM days
    CROSS JOIN growth_baseline
    LEFT JOIN daily_growth dg ON dg.day = days.day
)
SELECT
    active_totals.logical_bytes,
    active_totals.active_files,
    (
        SELECT count(*)::bigint
        FROM /* TEMPLATE: schema */files f
        WHERE f.user_id = sqlc.arg(user_id)
          AND f.kind = 'folder'
          AND f.status = 'active'
    ) AS active_folders,
    trashed_summary.trashed_files,
    trashed_summary.trash_bytes,
    COALESCE((
        SELECT sum(fp.stored_size)
        FROM /* TEMPLATE: schema */file_parts fp
        JOIN trashed_files tf ON tf.id = fp.file_id
        WHERE tf.kind = 'file'
    ), 0)::bigint AS cleanup_trash_bytes,
    COALESCE((
        SELECT sum(up.stored_size)
        FROM /* TEMPLATE: schema */upload_parts up
        JOIN stale_sessions ss ON ss.id = up.upload_id
        WHERE up.state = 'stored'
    ), 0)::bigint AS stale_upload_bytes,
    (
        SELECT count(*)::bigint
        FROM stale_sessions
    ) AS stale_uploads,
    COALESCE((
        SELECT jsonb_agg(
            jsonb_build_object(
                'day', to_char(gp.day, 'YYYY-MM-DD'),
                'added_bytes', gp.added_bytes,
                'logical_bytes', gp.logical_bytes
            ) ORDER BY gp.day
        )
        FROM growth_points gp
    ), '[]'::jsonb)::jsonb AS growth,
    COALESCE((
        SELECT jsonb_agg(
            jsonb_build_object(
                'category', cs.category,
                'total_files', cs.total_files,
                'total_size', cs.total_size
            ) ORDER BY cs.category
        )
        FROM category_stats cs
        WHERE cs.total_files > 0
    ), '[]'::jsonb)::jsonb AS categories,
    COALESCE((
        SELECT jsonb_agg(
            jsonb_build_object(
                'channel_id', ch.channel_id,
                'name', ch.name,
                'selected', ch.selected,
                'health', ch.health,
                'last_checked_at', ch.last_checked_at,
                'part_count', ch.part_count,
                'stored_bytes', ch.stored_bytes
            ) ORDER BY ch.selected DESC, ch.stored_bytes DESC, ch.channel_id
        )
        FROM (
            SELECT
                c.channel_id,
                c.name,
                c.selected,
                c.health::text AS health,
                c.last_checked_at,
                COALESCE(ucs.part_count, 0)::bigint AS part_count,
                COALESCE(ucs.stored_bytes, 0)::bigint AS stored_bytes
            FROM /* TEMPLATE: schema */channels c
            LEFT JOIN /* TEMPLATE: schema */user_channel_storage_stats ucs
                ON ucs.user_id = c.user_id
               AND ucs.channel_id = c.channel_id
            WHERE c.user_id = sqlc.arg(user_id)
        ) ch
    ), '[]'::jsonb)::jsonb AS channels,
    COALESCE((
        SELECT jsonb_agg(
            jsonb_build_object(
                'id', act.id,
                'event_type', act.event_type,
                'resource_type', act.resource_type,
                'resource_id', act.resource_id,
                'payload', act.payload,
                'occurred_at', act.occurred_at
            ) ORDER BY act.id DESC
        )
        FROM (
            SELECT id, event_type, resource_type, resource_id, payload, occurred_at
            FROM /* TEMPLATE: schema */user_events
            WHERE user_id = sqlc.arg(user_id)
              AND event_type IN (
                'file.created', 'file.trashed', 'file.restored', 'file.purged',
                'upload.completed', 'upload.aborted', 'upload.expired',
                'share.created', 'share.deleted',
                'channel.created', 'channel.updated', 'channel.deleted'
              )
            ORDER BY id DESC
            LIMIT sqlc.arg(activity_limit)
        ) act
    ), '[]'::jsonb)::jsonb AS activity
FROM active_totals
CROSS JOIN trashed_summary;
