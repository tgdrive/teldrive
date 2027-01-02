-- name: GetFileForUser :one
SELECT *
FROM /* TEMPLATE: schema */files
WHERE id = sqlc.arg(file_id)
  AND user_id = sqlc.arg(user_id);

-- name: GetPublicFileByID :one
SELECT *
FROM /* TEMPLATE: schema */files
WHERE id = sqlc.arg(file_id)
  AND kind = 'file'
  AND status = 'active';

-- name: CountBookmarkableFiles :one
SELECT count(DISTINCT file.id)::integer
FROM /* TEMPLATE: schema */files AS file
WHERE file.user_id = sqlc.arg(user_id)
  AND file.id = ANY(sqlc.arg(file_ids)::uuid[])
  AND file.status = 'active';

-- name: AddFileBookmarks :exec
INSERT INTO /* TEMPLATE: schema */file_bookmarks (user_id, file_id)
SELECT sqlc.arg(user_id), input.file_id
FROM unnest(sqlc.arg(file_ids)::uuid[]) AS input(file_id)
ON CONFLICT (user_id, file_id) DO NOTHING;

-- name: RemoveFileBookmarks :exec
DELETE FROM /* TEMPLATE: schema */file_bookmarks
WHERE user_id = sqlc.arg(user_id)
  AND file_id = ANY(sqlc.arg(file_ids)::uuid[]);

-- name: GetActiveFolderForUser :one
SELECT *
FROM /* TEMPLATE: schema */files
WHERE id = sqlc.arg(folder_id)
  AND user_id = sqlc.arg(user_id)
  AND kind = 'folder'
  AND status = 'active';

-- name: ListFiles :many
SELECT *
FROM /* TEMPLATE: schema */files
WHERE files.user_id = sqlc.arg(user_id)
  AND (
    files.parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)::uuid
    OR (
      sqlc.arg(status)::/* TEMPLATE: schema */file_status = 'trashed'
      AND sqlc.narg(parent_id)::uuid IS NULL
      AND files.parent_id IS NOT NULL
      AND NOT EXISTS (
        SELECT 1
        FROM /* TEMPLATE: schema */files parent
        WHERE parent.id = files.parent_id
          AND parent.user_id = files.user_id
          AND parent.status = 'trashed'
      )
    )
  )
  AND files.status = sqlc.arg(status)::/* TEMPLATE: schema */file_status
  AND (sqlc.narg(kind)::/* TEMPLATE: schema */file_kind IS NULL OR files.kind = sqlc.narg(kind)::/* TEMPLATE: schema */file_kind)
  AND (
    sqlc.narg(search)::text IS NULL
    OR (sqlc.narg(search)::text !~ '[[:space:]]' AND files.name % sqlc.narg(search)::text)
    OR files.name ILIKE '%' || sqlc.narg(search)::text || '%'
    OR (
      -- Seed candidates through files_name_search_idx before checking every term.
      files.name ILIKE (
        SELECT '%' || term.value || '%'
        FROM regexp_split_to_table(trim(sqlc.narg(search)::text), '[[:space:]]+') AS term(value)
        ORDER BY length(term.value) DESC
        LIMIT 1
      )
      AND NOT EXISTS (
        SELECT 1
        FROM regexp_split_to_table(trim(sqlc.narg(search)::text), '[[:space:]]+') AS term(value)
        WHERE files.name NOT ILIKE '%' || term.value || '%'
      )
    )
  )
  AND (
    sqlc.narg(after_name)::text IS NULL
    OR (
      (kind <> 'folder', name COLLATE /* TEMPLATE: schema */natural_name, id) >
      (
        (SELECT cursor.kind <> 'folder' FROM /* TEMPLATE: schema */files cursor WHERE cursor.id = sqlc.narg(after_id)::uuid AND cursor.user_id = sqlc.arg(user_id)),
        sqlc.narg(after_name)::text COLLATE /* TEMPLATE: schema */natural_name,
        sqlc.narg(after_id)::uuid
      )
    )
  )
ORDER BY (kind <> 'folder'), name COLLATE /* TEMPLATE: schema */natural_name, id
LIMIT sqlc.arg(page_size);

-- name: CreateFolder :one
INSERT INTO /* TEMPLATE: schema */files (
    id,
    user_id,
    parent_id,
    name,
    kind,
    mime_type,
    size,
    encryption,
    status,
    mod_time
) VALUES (
    sqlc.arg(id),
    sqlc.arg(user_id),
    sqlc.narg(parent_id),
    sqlc.arg(name),
    'folder',
    'inode/directory',
    0,
    false,
    'active',
    sqlc.arg(mod_time)
)
RETURNING *;

-- name: UpdateFileMetadata :one
UPDATE /* TEMPLATE: schema */files
SET name = COALESCE(sqlc.narg(name), name),
    mod_time = COALESCE(sqlc.narg(mod_time), mod_time),
    generation = generation + 1,
    updated_at = now()
WHERE id = sqlc.arg(file_id)
  AND user_id = sqlc.arg(user_id)
  AND status = 'active'
  AND (
    sqlc.narg(expected_generation)::bigint IS NULL
    OR generation = sqlc.narg(expected_generation)::bigint
  )
RETURNING *;

-- name: MoveFile :one
UPDATE /* TEMPLATE: schema */files
SET parent_id = sqlc.narg(parent_id),
    generation = generation + 1,
    updated_at = now()
WHERE id = sqlc.arg(file_id)
  AND user_id = sqlc.arg(user_id)
  AND status = 'active'
  AND (
    sqlc.narg(expected_generation)::bigint IS NULL
    OR generation = sqlc.narg(expected_generation)::bigint
  )
RETURNING *;

-- name: TrashFile :one
UPDATE /* TEMPLATE: schema */files
SET status = 'trashed',
    deleted_at = now(),
    generation = generation + 1,
    updated_at = now()
WHERE id = sqlc.arg(file_id)
  AND user_id = sqlc.arg(user_id)
  AND status = 'active'
RETURNING *;

-- name: RestoreFileSubtree :many
WITH RECURSIVE target AS (
  SELECT root.id
  FROM /* TEMPLATE: schema */files root
  WHERE root.id = sqlc.arg(file_id)
    AND root.user_id = sqlc.arg(user_id)
    AND root.status = 'trashed'
    AND (
      root.parent_id IS NULL
      OR EXISTS (
        SELECT 1
        FROM /* TEMPLATE: schema */files parent
        WHERE parent.id = root.parent_id
          AND parent.user_id = root.user_id
          AND parent.status = 'active'
      )
    )
  UNION ALL
  SELECT child.id
  FROM /* TEMPLATE: schema */files child
  JOIN target parent ON child.parent_id = parent.id
  WHERE child.user_id = sqlc.arg(user_id)
    AND child.status = 'trashed'
)
UPDATE /* TEMPLATE: schema */files AS target_file
SET status = 'active',
    deleted_at = NULL,
    generation = target_file.generation + 1,
    updated_at = now()
WHERE target_file.user_id = sqlc.arg(user_id)
  AND target_file.id IN (SELECT target.id FROM target)
RETURNING target_file.*;

-- name: MarkFileDeletionPending :one
UPDATE /* TEMPLATE: schema */files
SET status = 'deletion_pending',
    deleted_at = COALESCE(deleted_at, now()),
    generation = generation + 1,
    updated_at = now()
WHERE id = sqlc.arg(file_id)
  AND user_id = sqlc.arg(user_id)
  AND status = 'trashed'
RETURNING *;

-- name: DeleteFileCatalogRowsByIDs :execrows
DELETE FROM /* TEMPLATE: schema */files
WHERE id = ANY(sqlc.arg(file_ids)::uuid[])
  AND user_id = sqlc.arg(user_id)
  AND status = 'deletion_pending';

-- Recursive move-cycle validation will be implemented as a hand-reviewed query in the file service.

-- name: ListFileParts :many
SELECT *
FROM /* TEMPLATE: schema */file_parts
WHERE file_id = sqlc.arg(file_id)
ORDER BY part_no;

-- name: ListFilePartsByFileIDs :many
SELECT *
FROM /* TEMPLATE: schema */file_parts
WHERE file_id = ANY(sqlc.arg(file_ids)::uuid[])
ORDER BY file_id, part_no;

-- name: SumFilePartSizes :one
SELECT
    COALESCE(sum(plain_size), 0)::bigint AS plain_size,
    COALESCE(sum(stored_size), 0)::bigint AS stored_size,
    count(*)::integer AS part_count
FROM /* TEMPLATE: schema */file_parts
WHERE file_id = sqlc.arg(file_id);

-- name: ResolveActiveChildFolder :one
SELECT f1.id
FROM /* TEMPLATE: schema */files f1
WHERE sqlc.narg(parent_id)::uuid IS NOT NULL
  AND f1.user_id = sqlc.arg(user_id)
  AND f1.parent_id = sqlc.narg(parent_id)::uuid
  AND f1.name = sqlc.arg(name)
  AND f1.kind = 'folder'
  AND f1.status = 'active'
UNION ALL
SELECT f2.id
FROM /* TEMPLATE: schema */files f2
WHERE sqlc.narg(parent_id)::uuid IS NULL
  AND f2.user_id = sqlc.arg(user_id)
  AND f2.parent_id IS NULL
  AND f2.name = sqlc.arg(name)
  AND f2.kind = 'folder'
  AND f2.status = 'active';

-- name: ResolveActiveChild :one
SELECT f1.*
FROM /* TEMPLATE: schema */files f1
WHERE sqlc.narg(parent_id)::uuid IS NOT NULL
  AND f1.user_id = sqlc.arg(user_id)
  AND f1.parent_id = sqlc.narg(parent_id)::uuid
  AND f1.name = sqlc.arg(name)
  AND f1.status = 'active'
UNION ALL
SELECT f2.*
FROM /* TEMPLATE: schema */files f2
WHERE sqlc.narg(parent_id)::uuid IS NULL
  AND f2.user_id = sqlc.arg(user_id)
  AND f2.parent_id IS NULL
  AND f2.name = sqlc.arg(name)
  AND f2.status = 'active';

-- name: ListFilesAdvanced :many
-- A search over the whole drive needs no walk: user_id already limits the rows.
-- A folder search walks folders only, never every file below them.
WITH RECURSIVE scope_folders AS (
  SELECT selected.id
  FROM /* TEMPLATE: schema */files selected
  WHERE sqlc.arg(scope)::text = 'recursive'
    AND selected.id = sqlc.narg(scope_folder)::uuid
    AND selected.user_id = sqlc.arg(user_id)
    AND selected.kind = 'folder' AND selected.status = 'active'
  UNION ALL
  SELECT child.id
  FROM /* TEMPLATE: schema */files child
  JOIN scope_folders parent ON child.parent_id = parent.id
  WHERE child.user_id = sqlc.arg(user_id) AND child.kind = 'folder'
)
SELECT f.*
FROM /* TEMPLATE: schema */files f
WHERE f.user_id = sqlc.arg(user_id)
  AND (
    (sqlc.arg(scope)::text = 'folder' AND f.parent_id IS NOT DISTINCT FROM sqlc.narg(parent_id)::uuid)
    OR (
      sqlc.arg(scope)::text <> 'folder'
      AND (
        sqlc.narg(scope_folder)::uuid IS NULL
        OR f.parent_id IN (SELECT id FROM scope_folders)
      )
    )
    OR (
      sqlc.arg(status)::/* TEMPLATE: schema */file_status = 'trashed'
      AND sqlc.narg(parent_id)::uuid IS NULL
      AND f.parent_id IS NOT NULL
      AND NOT EXISTS (
        SELECT 1
        FROM /* TEMPLATE: schema */files parent
        WHERE parent.id = f.parent_id
          AND parent.user_id = f.user_id
          AND parent.status = 'trashed'
      )
    )
  )
  AND f.status = sqlc.arg(status)::/* TEMPLATE: schema */file_status
  AND (
    NOT sqlc.arg(bookmarked)::boolean
    OR EXISTS (
      SELECT 1 FROM /* TEMPLATE: schema */file_bookmarks bookmark
      WHERE bookmark.user_id = f.user_id AND bookmark.file_id = f.id
    )
  )
  AND (sqlc.narg(kind)::/* TEMPLATE: schema */file_kind IS NULL OR f.kind = sqlc.narg(kind)::/* TEMPLATE: schema */file_kind)
  AND (sqlc.narg(encrypted)::boolean IS NULL OR f.encryption = sqlc.narg(encrypted)::boolean)
  AND (
    sqlc.narg(search)::text IS NULL
    OR (sqlc.arg(search_type)::text = 'regex' AND f.name ~* sqlc.narg(search)::text)
    OR (
      sqlc.arg(search_type)::text = 'text'
      AND (
        (sqlc.narg(search)::text !~ '[[:space:]]' AND f.name % sqlc.narg(search)::text)
        OR f.name ILIKE '%' || sqlc.narg(search)::text || '%'
        OR (
          -- Seed candidates through files_name_search_idx before checking every term.
          f.name ILIKE (
            SELECT '%' || term.value || '%'
            FROM regexp_split_to_table(trim(sqlc.narg(search)::text), '[[:space:]]+') AS term(value)
            ORDER BY length(term.value) DESC
            LIMIT 1
          )
          AND NOT EXISTS (
            SELECT 1
            FROM regexp_split_to_table(trim(sqlc.narg(search)::text), '[[:space:]]+') AS term(value)
            WHERE f.name NOT ILIKE '%' || term.value || '%'
          )
        )
      )
    )
  )
  AND (
    cardinality(sqlc.arg(categories)::text[]) = 0
    OR (CASE
      WHEN f.kind = 'folder' THEN 'other'
      WHEN lower(COALESCE(f.mime_type, '')) LIKE 'image/%' THEN 'image'
      WHEN lower(COALESCE(f.mime_type, '')) LIKE 'audio/%' THEN 'audio'
      WHEN lower(COALESCE(f.mime_type, '')) LIKE 'video/%' THEN 'video'
      WHEN lower(COALESCE(f.mime_type, '')) LIKE 'text/%'
        OR lower(COALESCE(f.mime_type, '')) IN (
          'application/pdf', 'application/json', 'application/xml',
          'application/msword', 'application/rtf',
          'application/vnd.ms-excel', 'application/vnd.ms-powerpoint',
          'application/vnd.openxmlformats-officedocument.wordprocessingml.document',
          'application/vnd.openxmlformats-officedocument.spreadsheetml.sheet',
          'application/vnd.openxmlformats-officedocument.presentationml.presentation'
        ) THEN 'document'
      WHEN lower(COALESCE(f.mime_type, '')) IN (
          'application/zip', 'application/x-rar-compressed', 'application/x-7z-compressed',
          'application/x-tar', 'application/gzip', 'application/x-bzip2', 'application/x-xz'
        ) OR lower(f.name) ~ '\.(zip|rar|7z|tar|gz|tgz|bz2|xz)$' THEN 'archive'
      ELSE 'other'
    END) = ANY(sqlc.arg(categories)::text[])
  )
  AND (sqlc.narg(updated_after)::timestamptz IS NULL OR f.updated_at >= sqlc.narg(updated_after)::timestamptz)
  AND (sqlc.narg(updated_before)::timestamptz IS NULL OR f.updated_at < sqlc.narg(updated_before)::timestamptz)
  AND (
    sqlc.narg(after_id)::uuid IS NULL
    OR (
      (SELECT cursor.kind = 'folder' FROM /* TEMPLATE: schema */files cursor WHERE cursor.id = sqlc.narg(after_id)::uuid AND cursor.user_id = sqlc.arg(user_id))
      AND (
        f.kind <> 'folder'
        OR (f.name COLLATE /* TEMPLATE: schema */natural_name, f.id) >
          (SELECT cursor.name COLLATE /* TEMPLATE: schema */natural_name, cursor.id FROM /* TEMPLATE: schema */files cursor WHERE cursor.id = sqlc.narg(after_id)::uuid AND cursor.user_id = sqlc.arg(user_id))
      )
    )
    OR (
      f.kind <> 'folder'
      AND (SELECT cursor.kind <> 'folder' FROM /* TEMPLATE: schema */files cursor WHERE cursor.id = sqlc.narg(after_id)::uuid AND cursor.user_id = sqlc.arg(user_id))
      AND (
        (
      sqlc.arg(sort_by)::text = 'name'
      AND sqlc.narg(after_name)::text IS NOT NULL
      AND (
        (sqlc.arg(sort_order)::text = 'asc' AND (f.name COLLATE /* TEMPLATE: schema */natural_name, f.id) > (sqlc.narg(after_name)::text COLLATE /* TEMPLATE: schema */natural_name, sqlc.narg(after_id)::uuid))
        OR (sqlc.arg(sort_order)::text = 'desc' AND (f.name COLLATE /* TEMPLATE: schema */natural_name, f.id) < (sqlc.narg(after_name)::text COLLATE /* TEMPLATE: schema */natural_name, sqlc.narg(after_id)::uuid))
      )
        )
        OR (
      sqlc.arg(sort_by)::text = 'updatedAt'
      AND sqlc.narg(after_updated_at)::timestamptz IS NOT NULL
      AND (
        (sqlc.arg(sort_order)::text = 'asc' AND (f.updated_at, f.id) > (sqlc.narg(after_updated_at)::timestamptz, sqlc.narg(after_id)::uuid))
        OR (sqlc.arg(sort_order)::text = 'desc' AND (f.updated_at, f.id) < (sqlc.narg(after_updated_at)::timestamptz, sqlc.narg(after_id)::uuid))
      )
        )
        OR (
      sqlc.arg(sort_by)::text = 'size'
      AND sqlc.narg(after_size)::bigint IS NOT NULL
      AND (
        (sqlc.arg(sort_order)::text = 'asc' AND (COALESCE(f.size, -1), f.id) > (sqlc.narg(after_size)::bigint, sqlc.narg(after_id)::uuid))
        OR (sqlc.arg(sort_order)::text = 'desc' AND (COALESCE(f.size, -1), f.id) < (sqlc.narg(after_size)::bigint, sqlc.narg(after_id)::uuid))
      )
        )
        OR (
      sqlc.arg(sort_by)::text = 'id'
      AND (
        (sqlc.arg(sort_order)::text = 'asc' AND f.id > sqlc.narg(after_id)::uuid)
        OR (sqlc.arg(sort_order)::text = 'desc' AND f.id < sqlc.narg(after_id)::uuid)
      )
        )
      )
    )
  )
ORDER BY
  (f.kind <> 'folder'),
  CASE WHEN f.kind = 'folder' THEN f.name END COLLATE /* TEMPLATE: schema */natural_name ASC,
  CASE WHEN f.kind = 'folder' THEN f.id END ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_order)::text = 'asc' THEN f.name END COLLATE /* TEMPLATE: schema */natural_name ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'name' AND sqlc.arg(sort_order)::text = 'desc' THEN f.name END COLLATE /* TEMPLATE: schema */natural_name DESC,
  CASE WHEN sqlc.arg(sort_by)::text = 'updatedAt' AND sqlc.arg(sort_order)::text = 'asc' THEN f.updated_at END ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'updatedAt' AND sqlc.arg(sort_order)::text = 'desc' THEN f.updated_at END DESC,
  CASE WHEN sqlc.arg(sort_by)::text = 'size' AND sqlc.arg(sort_order)::text = 'asc' THEN COALESCE(f.size, -1) END ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'size' AND sqlc.arg(sort_order)::text = 'desc' THEN COALESCE(f.size, -1) END DESC,
  CASE WHEN sqlc.arg(sort_by)::text = 'id' AND sqlc.arg(sort_order)::text = 'asc' THEN f.id END ASC,
  CASE WHEN sqlc.arg(sort_by)::text = 'id' AND sqlc.arg(sort_order)::text = 'desc' THEN f.id END DESC,
  CASE WHEN sqlc.arg(sort_order)::text = 'asc' THEN f.id END ASC,
  CASE WHEN sqlc.arg(sort_order)::text = 'desc' THEN f.id END DESC
LIMIT sqlc.arg(page_size);

-- name: ListFileParentPaths :many
WITH RECURSIVE ancestors AS (
  SELECT f.id AS listed_id, f.parent_id AS ancestor_id, 0 AS depth
  FROM /* TEMPLATE: schema */files f
  WHERE f.user_id = sqlc.arg(user_id) AND f.id = ANY(sqlc.arg(file_ids)::uuid[])
  UNION ALL
  SELECT a.listed_id, parent.parent_id, a.depth + 1
  FROM ancestors a
  JOIN /* TEMPLATE: schema */files parent ON parent.id = a.ancestor_id
  WHERE parent.user_id = sqlc.arg(user_id)
)
SELECT a.listed_id AS file_id,
       COALESCE('/' || string_agg(node.name, '/' ORDER BY a.depth DESC) FILTER (WHERE node.id IS NOT NULL), '/')::text AS parent_path
FROM ancestors a
LEFT JOIN /* TEMPLATE: schema */files node ON node.id = a.ancestor_id AND node.user_id = sqlc.arg(user_id)
GROUP BY a.listed_id;

-- name: ListFileCategoryStatistics :many
SELECT
  category,
  total_files,
  total_size
FROM /* TEMPLATE: schema */user_category_stats
WHERE user_id = sqlc.arg(user_id)
  AND total_files > 0
ORDER BY category;

-- name: GetDriveStatistics :one
WITH active_files AS (
  SELECT
    COALESCE(sum(ucs.total_files), 0)::bigint AS total_files,
    COALESCE(sum(ucs.total_size), 0)::bigint AS total_bytes
  FROM /* TEMPLATE: schema */user_category_stats ucs
  WHERE ucs.user_id = sqlc.arg(user_id)
)
SELECT
  active_files.total_files,
  (SELECT count(*)::bigint FROM /* TEMPLATE: schema */files f WHERE f.user_id = sqlc.arg(user_id) AND f.kind = 'folder' AND f.status = 'active') AS total_folders,
  active_files.total_bytes,
  (SELECT count(*)::bigint FROM /* TEMPLATE: schema */files f WHERE f.user_id = sqlc.arg(user_id) AND f.status = 'trashed') AS trashed_files,
  (SELECT count(*)::bigint FROM /* TEMPLATE: schema */file_shares fs WHERE fs.owner_id = sqlc.arg(user_id) AND fs.revoked_at IS NULL AND (fs.expires_at IS NULL OR fs.expires_at > now())) AS active_shares,
  (SELECT count(*)::bigint FROM /* TEMPLATE: schema */upload_sessions us WHERE us.user_id = sqlc.arg(user_id) AND us.state IN ('open', 'completing')) AS open_uploads
FROM active_files;

-- name: LockActiveFiles :many
SELECT *
FROM /* TEMPLATE: schema */files
WHERE user_id = sqlc.arg(user_id)
  AND id = ANY(sqlc.arg(file_ids)::uuid[])
  AND status = 'active'
FOR UPDATE;

-- name: LockActiveFolder :one
SELECT *
FROM /* TEMPLATE: schema */files
WHERE id = sqlc.arg(folder_id)
  AND user_id = sqlc.arg(user_id)
  AND kind = 'folder'
  AND status = 'active'
FOR UPDATE;

-- name: LockActiveDestinationEntries :many
SELECT id, name
FROM /* TEMPLATE: schema */files
WHERE user_id = sqlc.arg(user_id)
  AND parent_id = sqlc.arg(parent_id)::uuid
  AND status = 'active'
FOR UPDATE;

-- name: LockActiveRootDestinationEntries :many
SELECT id, name
FROM /* TEMPLATE: schema */files
WHERE user_id = sqlc.arg(user_id)
  AND parent_id IS NULL
  AND status = 'active'
FOR UPDATE;

-- name: ListFileAncestorIDs :many
WITH RECURSIVE ancestors AS (
  SELECT file.id, file.parent_id
  FROM /* TEMPLATE: schema */files AS file
  WHERE file.id = sqlc.arg(file_id)
    AND file.user_id = sqlc.arg(user_id)
  UNION ALL
  SELECT parent.id, parent.parent_id
  FROM /* TEMPLATE: schema */files AS parent
  JOIN ancestors AS child ON parent.id = child.parent_id
  WHERE parent.user_id = sqlc.arg(user_id)
)
SELECT id FROM ancestors;

-- name: ListFileSubtreeIDs :many
WITH RECURSIVE subtree AS (
  SELECT root.id FROM /* TEMPLATE: schema */files root WHERE root.id = sqlc.arg(file_id) AND root.user_id = sqlc.arg(user_id)
  UNION ALL
  SELECT f.id FROM /* TEMPLATE: schema */files f JOIN subtree s ON f.parent_id = s.id WHERE f.user_id = sqlc.arg(user_id)
)
SELECT id FROM subtree;

-- name: TrashFileSubtrees :many
WITH RECURSIVE target AS (
  SELECT root.id
  FROM /* TEMPLATE: schema */files root
  WHERE root.user_id = sqlc.arg(user_id)
    AND root.id = ANY(sqlc.arg(file_ids)::uuid[])
    AND root.status = 'active'
  UNION
  SELECT child.id
  FROM /* TEMPLATE: schema */files child
  JOIN target parent ON child.parent_id = parent.id
  WHERE child.user_id = sqlc.arg(user_id)
    AND child.status = 'active'
)
UPDATE /* TEMPLATE: schema */files AS target_file
SET status = 'trashed',
    deleted_at = now(),
    generation = target_file.generation + 1,
    updated_at = now()
WHERE target_file.user_id = sqlc.arg(user_id)
  AND target_file.id IN (SELECT target.id FROM target)
RETURNING target_file.*;

-- name: RevokeSharesForFileSubtrees :exec
WITH RECURSIVE target AS (
  SELECT root.id FROM /* TEMPLATE: schema */files root WHERE root.user_id = sqlc.arg(user_id) AND root.id = ANY(sqlc.arg(file_ids)::uuid[])
  UNION
  SELECT child.id FROM /* TEMPLATE: schema */files child JOIN target parent ON child.parent_id = parent.id WHERE child.user_id = sqlc.arg(user_id)
)
UPDATE /* TEMPLATE: schema */file_shares AS share
SET revoked_at = COALESCE(share.revoked_at, now())
WHERE share.owner_id = sqlc.arg(user_id)
  AND share.revoked_at IS NULL
  AND share.file_id IN (SELECT target.id FROM target);

-- name: MarkFileSubtreeDeletionPending :exec
WITH RECURSIVE target AS (
  SELECT root.id FROM /* TEMPLATE: schema */files root WHERE root.id = sqlc.arg(file_id) AND root.user_id = sqlc.arg(user_id) AND root.status = 'active'
  UNION ALL
  SELECT child.id FROM /* TEMPLATE: schema */files child JOIN target parent ON child.parent_id = parent.id WHERE child.user_id = sqlc.arg(user_id) AND child.status = 'active'
)
UPDATE /* TEMPLATE: schema */files AS target_file
SET status = 'deletion_pending',
    deleted_at = COALESCE(target_file.deleted_at, now()),
    generation = target_file.generation + 1,
    updated_at = now()
WHERE target_file.user_id = sqlc.arg(user_id) AND target_file.id IN (SELECT target.id FROM target);

-- name: MarkFileSubtreesDeletionPending :exec
WITH RECURSIVE target AS (
  SELECT root.id
  FROM /* TEMPLATE: schema */files AS root
  WHERE root.id = ANY(sqlc.arg(file_ids)::uuid[])
    AND root.user_id = sqlc.arg(user_id)
    AND root.status = 'active'
  UNION
  SELECT child.id
  FROM /* TEMPLATE: schema */files AS child
  JOIN target AS parent ON child.parent_id = parent.id
  WHERE child.user_id = sqlc.arg(user_id)
    AND child.status = 'active'
)
UPDATE /* TEMPLATE: schema */files AS target_file
SET status = 'deletion_pending',
    deleted_at = COALESCE(target_file.deleted_at, now()),
    generation = target_file.generation + 1,
    updated_at = now()
WHERE target_file.user_id = sqlc.arg(user_id)
  AND target_file.id IN (SELECT target.id FROM target);

-- name: RevokeSharesForFileSubtree :exec
WITH RECURSIVE target AS (
  SELECT root.id FROM /* TEMPLATE: schema */files root WHERE root.id = sqlc.arg(file_id) AND root.user_id = sqlc.arg(user_id)
  UNION ALL
  SELECT child.id FROM /* TEMPLATE: schema */files child JOIN target parent ON child.parent_id = parent.id WHERE child.user_id = sqlc.arg(user_id)
)
UPDATE /* TEMPLATE: schema */file_shares AS share
SET revoked_at = COALESCE(share.revoked_at, now())
WHERE share.owner_id = sqlc.arg(user_id)
  AND share.revoked_at IS NULL
  AND share.file_id IN (SELECT target.id FROM target);

-- name: ListActiveNames :many
SELECT f1.name
FROM /* TEMPLATE: schema */files f1
WHERE sqlc.narg(parent_id)::uuid IS NOT NULL
  AND f1.user_id = sqlc.arg(user_id)
  AND f1.parent_id = sqlc.narg(parent_id)::uuid
  AND f1.status = 'active'
  AND (sqlc.narg(exclude_id)::uuid IS NULL OR f1.id <> sqlc.narg(exclude_id)::uuid)
UNION ALL
SELECT f2.name
FROM /* TEMPLATE: schema */files f2
WHERE sqlc.narg(parent_id)::uuid IS NULL
  AND f2.user_id = sqlc.arg(user_id)
  AND f2.parent_id IS NULL
  AND f2.status = 'active'
  AND (sqlc.narg(exclude_id)::uuid IS NULL OR f2.id <> sqlc.narg(exclude_id)::uuid);

-- name: MoveFilesWithNames :many
WITH arrays AS (
  SELECT sqlc.arg(file_ids)::uuid[] AS file_ids,
         sqlc.arg(names)::text[] AS names
), input AS (
  SELECT arrays.file_ids[index] AS file_id,
         arrays.names[index] AS name
  FROM arrays
  CROSS JOIN LATERAL generate_subscripts(arrays.file_ids, 1) AS index
)
UPDATE /* TEMPLATE: schema */files AS file
SET parent_id = sqlc.narg(parent_id),
    name = input.name,
    generation = file.generation + 1,
    updated_at = now()
FROM input
WHERE file.id = input.file_id
  AND file.user_id = sqlc.arg(user_id)
  AND file.status = 'active'
  AND (sqlc.narg(expected_generation)::bigint IS NULL OR file.generation = sqlc.narg(expected_generation)::bigint)
RETURNING file.*;

-- name: LoadFileSubtree :many
WITH RECURSIVE tree AS (
    SELECT f.*, 0::integer AS depth
    FROM /* TEMPLATE: schema */files f
    WHERE f.id = sqlc.arg(root_id) AND f.user_id = sqlc.arg(user_id)
    UNION ALL
    SELECT child.*, tree.depth + 1
    FROM /* TEMPLATE: schema */files child
    JOIN tree ON child.parent_id = tree.id
    WHERE child.user_id = sqlc.arg(user_id) AND child.status = 'active'
)
SELECT id, user_id, parent_id, name, kind, mime_type, size,
       hash_algorithm, hash_value, encryption, encryption_key_version, status,
       mod_time, generation, created_at, updated_at, deleted_at, depth
FROM tree
ORDER BY depth, id;

-- name: LoadFileSubtrees :many
WITH RECURSIVE tree AS (
    SELECT f.*, 0::integer AS depth
    FROM /* TEMPLATE: schema */files f
    WHERE f.id = ANY(sqlc.arg(root_ids)::uuid[])
      AND f.user_id = sqlc.arg(user_id)
    UNION ALL
    SELECT child.*, tree.depth + 1
    FROM /* TEMPLATE: schema */files child
    JOIN tree ON child.parent_id = tree.id
    WHERE child.user_id = sqlc.arg(user_id)
)
SELECT id, user_id, parent_id, name, kind, mime_type, size,
       hash_algorithm, hash_value, encryption, encryption_key_version, status,
       mod_time, generation, created_at, updated_at, deleted_at, depth
FROM tree
ORDER BY depth, id;

-- name: InsertCopiedFiles :many
INSERT INTO /* TEMPLATE: schema */files AS file (
    id, user_id, parent_id, name, kind, mime_type, size,
    hash_algorithm, hash_value, encryption, encryption_key_version,
    status, mod_time, generation
)
SELECT input.id, input.user_id, input.parent_id, input.name,
       input.kind::/* TEMPLATE: schema */file_kind, input.mime_type, input.size,
       input.hash_algorithm, input.hash_value, input.encryption,
       input.encryption_key_version, 'active', input.mod_time, 1
FROM jsonb_to_recordset(sqlc.arg(files)::jsonb) AS input(
    id uuid, user_id bigint, parent_id uuid, name text,
    kind text, mime_type text, size bigint, hash_algorithm text, hash_value text,
    encryption boolean, encryption_key_version integer, mod_time timestamptz
)
RETURNING file.*;

-- name: InsertCopiedFileParts :execrows
INSERT INTO /* TEMPLATE: schema */file_parts (
    file_id, part_no, channel_id, message_id, plain_size, stored_size,
    checksum, salt, block_hashes
)
SELECT input.file_id, input.part_no, input.channel_id, input.message_id,
       input.plain_size, input.stored_size, input.checksum, input.salt,
       decode(input.block_hashes, 'base64')
FROM jsonb_to_recordset(sqlc.arg(parts)::jsonb) AS input(
    file_id uuid, part_no integer, channel_id bigint, message_id bigint,
    plain_size bigint, stored_size bigint, checksum text, salt text,
    block_hashes text
);

-- name: MarkFileIDsDeletionPending :exec
UPDATE /* TEMPLATE: schema */files
SET status = 'deletion_pending',
    deleted_at = COALESCE(deleted_at, now()),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND id = ANY(sqlc.arg(file_ids)::uuid[]);

-- name: QueueFileSubtreePurge :many
WITH RECURSIVE target AS (
  SELECT root.id
  FROM /* TEMPLATE: schema */files root
  WHERE root.id = sqlc.arg(file_id)
    AND root.user_id = sqlc.arg(user_id)
    AND root.status = 'trashed'
  UNION ALL
  SELECT child.id
  FROM /* TEMPLATE: schema */files child
  JOIN target parent ON child.parent_id = parent.id
  WHERE child.user_id = sqlc.arg(user_id)
)
UPDATE /* TEMPLATE: schema */files AS target_file
SET status = 'deletion_pending',
    deleted_at = COALESCE(target_file.deleted_at, now()),
    updated_at = now()
WHERE target_file.user_id = sqlc.arg(user_id)
  AND target_file.id IN (SELECT target.id FROM target)
RETURNING target_file.*;


-- name: MarkAllTrashedDeletionPending :execrows
UPDATE /* TEMPLATE: schema */files
SET status = 'deletion_pending',
    deleted_at = COALESCE(deleted_at, now()),
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND status = 'trashed';

-- name: ListFilePartMessageRefs :many
SELECT channel_id, message_id
FROM /* TEMPLATE: schema */file_parts
WHERE file_id = ANY(sqlc.arg(file_ids)::uuid[])
ORDER BY channel_id, message_id;

-- name: DeleteFilePartsByFileIDs :exec
DELETE FROM /* TEMPLATE: schema */file_parts
WHERE file_id = ANY(sqlc.arg(file_ids)::uuid[]);

-- name: ClearUploadSessionParentsByFileIDs :exec
UPDATE /* TEMPLATE: schema */upload_sessions
SET parent_id = NULL,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)
  AND parent_id = ANY(sqlc.arg(file_ids)::uuid[]);

-- name: UpdateFilePartSizes :execrows
UPDATE /* TEMPLATE: schema */file_parts
SET plain_size = sqlc.arg(plain_size),
    stored_size = sqlc.arg(stored_size)
WHERE file_id = sqlc.arg(file_id)
  AND part_no = sqlc.arg(part_no)
  AND (plain_size IS NULL OR stored_size IS NULL);

-- name: UpdateFilePartSizesMany :execrows
UPDATE /* TEMPLATE: schema */file_parts AS part
SET plain_size = input.plain_size,
    stored_size = input.stored_size
FROM jsonb_to_recordset(sqlc.arg(parts)::jsonb) AS input(
    part_no integer, plain_size bigint, stored_size bigint
)
WHERE part.file_id = sqlc.arg(file_id)
  AND part.part_no = input.part_no
  AND (part.plain_size IS NULL OR part.stored_size IS NULL);



-- name: RollupFolderSizes :execrows
WITH RECURSIVE direct_totals AS (
  SELECT f.parent_id AS id, SUM(f.size) AS total
  FROM /* TEMPLATE: schema */files f
  WHERE f.kind = 'file'
    AND f.status = 'active'
    AND f.parent_id IS NOT NULL
  GROUP BY f.parent_id
),
-- Carry each folder's own total up to its ancestors using only folder rows.
carried AS (
  SELECT dt.id, dt.total
  FROM direct_totals dt
  UNION ALL
  SELECT f.parent_id, c.total
  FROM carried c
  JOIN /* TEMPLATE: schema */files f ON f.id = c.id
  WHERE f.kind = 'folder'
    AND f.parent_id IS NOT NULL
),
folder_totals AS (
  SELECT c.id, SUM(c.total)::bigint AS total
  FROM carried c
  GROUP BY c.id
)
UPDATE /* TEMPLATE: schema */files AS folder
SET size = desired.total
FROM (
  SELECT f.id AS id, COALESCE(folder_totals.total, 0)::bigint AS total
  FROM /* TEMPLATE: schema */files AS f
  LEFT JOIN folder_totals ON folder_totals.id = f.id
  WHERE f.kind = 'folder'
) AS desired
WHERE folder.id = desired.id
  AND folder.kind = 'folder'
  AND folder.size IS DISTINCT FROM desired.total;
