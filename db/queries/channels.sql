-- name: ListChannels :many
SELECT *
FROM /* TEMPLATE: schema */channels
WHERE user_id = sqlc.arg(user_id)
  AND (
    sqlc.narg(after_created_at)::timestamptz IS NULL
    OR (created_at, channel_id) < (
      sqlc.narg(after_created_at)::timestamptz,
      sqlc.narg(after_channel_id)::bigint
    )
  )
ORDER BY created_at DESC, channel_id DESC
LIMIT sqlc.arg(page_size);

-- name: GetChannelForUser :one
SELECT *
FROM /* TEMPLATE: schema */channels
WHERE user_id = sqlc.arg(user_id)
  AND channel_id = sqlc.arg(channel_id);

-- name: GetSelectedChannel :one
SELECT *
FROM /* TEMPLATE: schema */channels
WHERE user_id = sqlc.arg(user_id)
  AND selected;

-- name: CreateChannel :one
INSERT INTO /* TEMPLATE: schema */channels (
    channel_id,
    user_id,
    name,
    selected
) VALUES (
    sqlc.arg(channel_id),
    sqlc.arg(user_id),
    sqlc.arg(name),
    FALSE
)
RETURNING *;

-- name: ClearSelectedChannel :exec
UPDATE /* TEMPLATE: schema */channels
SET selected = FALSE,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND selected;

-- name: SelectChannel :one
UPDATE /* TEMPLATE: schema */channels
SET selected = TRUE,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND channel_id = sqlc.arg(channel_id)
RETURNING *;

-- name: UpdateChannelHealth :one
UPDATE /* TEMPLATE: schema */channels
SET health = sqlc.arg(health),
    last_checked_at = now(),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND channel_id = sqlc.arg(channel_id)
RETURNING *;

-- name: DeleteChannel :execrows
DELETE FROM /* TEMPLATE: schema */channels
WHERE user_id = sqlc.arg(user_id)
  AND channel_id = sqlc.arg(channel_id)
  AND NOT selected;
-- name: ListBots :many
SELECT *
FROM /* TEMPLATE: schema */bots
WHERE user_id = sqlc.arg(user_id)
  AND (
    sqlc.narg(after_created_at)::timestamptz IS NULL
    OR (created_at, bot_id) < (
      sqlc.narg(after_created_at)::timestamptz,
      sqlc.narg(after_bot_id)::bigint
    )
  )
ORDER BY created_at DESC, bot_id DESC
LIMIT sqlc.arg(page_size);

-- name: InsertPendingBots :many
INSERT INTO /* TEMPLATE: schema */bots AS bot (
    bot_id, user_id, token_ciphertext, enabled
)
SELECT input.bot_id, sqlc.arg(user_id), decode(input.token_ciphertext, 'base64'), false
FROM jsonb_to_recordset(sqlc.arg(bots)::jsonb) AS input(
    bot_id bigint, token_ciphertext text
)
ON CONFLICT (user_id, bot_id) DO UPDATE
SET token_ciphertext = EXCLUDED.token_ciphertext,
    last_error = NULL,
    retry_after = NULL,
    updated_at = now()
WHERE NOT bot.enabled
RETURNING bot.*;

-- name: GetBot :one
SELECT *
FROM /* TEMPLATE: schema */bots
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id);

-- name: ListBotIDs :many
SELECT bot_id
FROM /* TEMPLATE: schema */bots
WHERE user_id = sqlc.arg(user_id)
ORDER BY bot_id;

-- name: ActivateBot :one
UPDATE /* TEMPLATE: schema */bots
SET username = sqlc.arg(username),
    enabled = TRUE,
    consecutive_failures = 0,
    last_error = NULL,
    retry_after = NULL,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id)
RETURNING *;

-- name: MarkBotProvisionFailure :execrows
UPDATE /* TEMPLATE: schema */bots
SET enabled = FALSE,
    consecutive_failures = consecutive_failures + 1,
    last_error = sqlc.arg(last_error),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id);

-- name: DeleteBot :execrows
DELETE FROM /* TEMPLATE: schema */bots
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id);

-- name: ListEnabledBots :many
SELECT *
FROM /* TEMPLATE: schema */bots
WHERE user_id = sqlc.arg(user_id)
  AND enabled
ORDER BY bot_id;

-- name: ListUploadEligibleBots :many
SELECT *
FROM /* TEMPLATE: schema */bots
WHERE user_id = sqlc.arg(user_id)
  AND enabled
  AND (retry_after IS NULL OR retry_after <= now())
ORDER BY bot_id;

-- Downloads use the first N enabled bots; a bot that is backing off leaves a
-- gap instead of letting a bot beyond N take its place.
-- name: ListDownloadEligibleBots :many
SELECT download_bot.*
FROM (
    SELECT *
    FROM /* TEMPLATE: schema */bots
    WHERE user_id = sqlc.arg(user_id)
      AND enabled
    ORDER BY bot_id
    LIMIT sqlc.arg(download_bots)::int
) AS download_bot
WHERE download_bot.retry_after IS NULL OR download_bot.retry_after <= now()
ORDER BY download_bot.bot_id;

-- name: NextBotSelectionValue :one
INSERT INTO /* TEMPLATE: schema */bot_selection_counters (
    user_id,
    operation,
    next_value
) VALUES (
    sqlc.arg(user_id),
    sqlc.arg(operation),
    1
)
ON CONFLICT (user_id, operation) DO UPDATE
SET next_value = /* TEMPLATE: schema */bot_selection_counters.next_value + 1,
    updated_at = now()
RETURNING (next_value - 1)::bigint AS selection_value;
-- name: CountChannelReferences :one
SELECT (
    COALESCE((
        SELECT cpc.part_count
        FROM /* TEMPLATE: schema */channel_part_counts cpc
        WHERE cpc.channel_id = sqlc.arg(target_channel_id)
    ), 0) +
    (SELECT count(*) FROM /* TEMPLATE: schema */upload_parts up WHERE up.channel_id = sqlc.arg(target_channel_id))
)::bigint AS reference_count;

-- name: CountChannelStoredMessages :one
SELECT (
    COALESCE((
        SELECT cpc.part_count
        FROM /* TEMPLATE: schema */channel_part_counts cpc
        WHERE cpc.channel_id = sqlc.arg(target_channel_id)
    ), 0) +
    COALESCE((
        SELECT count(*)
        FROM /* TEMPLATE: schema */upload_parts up
        LEFT JOIN LATERAL (
            SELECT 1 AS found
            FROM /* TEMPLATE: schema */file_parts fp
            WHERE fp.channel_id = up.channel_id
              AND fp.message_id = up.message_id
            LIMIT 1
        ) existing ON true
        WHERE up.channel_id = sqlc.arg(target_channel_id)
          AND up.message_id IS NOT NULL
          AND existing.found IS NULL
    ), 0)
)::bigint AS stored_messages;

-- name: ListChannelsForOrphanCleanup :many
SELECT *
FROM /* TEMPLATE: schema */channels
ORDER BY user_id, channel_id;

-- name: ListReferencedMessageIDs :many
SELECT message_id
FROM (
    SELECT fp.message_id
    FROM /* TEMPLATE: schema */file_parts fp
    WHERE fp.channel_id = sqlc.arg(target_channel_id)
      AND fp.message_id = ANY(sqlc.arg(message_ids)::bigint[])
    UNION
    SELECT up.message_id
    FROM /* TEMPLATE: schema */upload_parts up
    WHERE up.channel_id = sqlc.arg(target_channel_id)
      AND up.message_id = ANY(sqlc.arg(message_ids)::bigint[])
) AS referenced_messages;

-- name: ListChannelReferencedParts :many
SELECT fp.message_id::bigint AS message_id, f.id AS file_id, f.name AS file_name, f.size AS file_size
FROM /* TEMPLATE: schema */file_parts fp
JOIN /* TEMPLATE: schema */files f ON f.id = fp.file_id
WHERE fp.channel_id = sqlc.arg(target_channel_id)
  AND f.user_id = sqlc.arg(target_user_id)
  AND f.status = 'active'
ORDER BY f.name, fp.message_id;

-- name: UpsertDiscoveredChannels :many
INSERT INTO /* TEMPLATE: schema */channels AS channel (
    channel_id, user_id, name, selected, health
)
SELECT input.channel_id, sqlc.arg(user_id), input.name, false, 'unknown'
FROM jsonb_to_recordset(sqlc.arg(channels)::jsonb) AS input(
    channel_id bigint, name text
)
ON CONFLICT (user_id, channel_id) DO UPDATE
SET name = EXCLUDED.name,
    updated_at = now()
RETURNING channel.*;

-- name: UpdateBotSession :execrows
UPDATE /* TEMPLATE: schema */bots
SET session = sqlc.arg(session),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id);

-- name: MarkBotUploadSuccess :execrows
UPDATE /* TEMPLATE: schema */bots
SET consecutive_failures = 0,
    last_error = NULL,
    last_used_at = now(),
    retry_after = NULL,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id);

-- name: MarkBotFailure :execrows
UPDATE /* TEMPLATE: schema */bots
SET consecutive_failures = consecutive_failures + 1,
    last_error = left(sqlc.arg(last_error), 1000),
    retry_after = now() + interval '30 seconds',
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id);

-- name: MarkBotTokenRevoked :execrows
UPDATE /* TEMPLATE: schema */bots
SET enabled = FALSE,
    consecutive_failures = consecutive_failures + 1,
    last_error = left(sqlc.arg(last_error), 1000),
    retry_after = NULL,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id);

-- name: ListBotsForHealthCheck :many
SELECT user_id, bot_id
FROM /* TEMPLATE: schema */bots
WHERE enabled
  AND (user_id, bot_id) > (sqlc.arg(after_user_id)::bigint, sqlc.arg(after_bot_id)::bigint)
ORDER BY user_id, bot_id
LIMIT sqlc.arg(page_size);

-- name: DisableUnhealthyBot :execrows
UPDATE /* TEMPLATE: schema */bots
SET enabled = FALSE,
    consecutive_failures = consecutive_failures + 1,
    last_error = 'Telegram bot token revoked or account deactivated',
    retry_after = NULL,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND bot_id = sqlc.arg(bot_id)
  AND enabled
  AND token_ciphertext = sqlc.arg(token_ciphertext);
