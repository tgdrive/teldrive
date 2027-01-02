package catalog

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/dbtypes"
)

const fileSelectColumns = `f.id, f.user_id, f.parent_id, f.name, f.kind, f.mime_type, f.size, f.hash_algorithm, f.hash_value, f.encryption, f.encryption_key_version, f.status, f.mod_time, f.generation, f.created_at, f.updated_at, f.deleted_at`

// categoryExcludesFolders reports whether filtering by categories can never match folders
// (file_category always maps folders to 'other').
func categoryExcludesFolders(categories []string) bool {
	if len(categories) == 0 {
		return false
	}
	for _, cat := range categories {
		if cat == "other" {
			return false
		}
	}
	return true
}

type sqlBuilder struct {
	buf  strings.Builder
	args []any
}

func (b *sqlBuilder) arg(v any) string {
	b.args = append(b.args, v)
	return fmt.Sprintf("$%d", len(b.args))
}

func statusLiteral(status sqlcgen.FileStatus) (string, bool) {
	switch status {
	case sqlcgen.FileStatusActive:
		return "'active'", true
	case sqlcgen.FileStatusTrashed:
		return "'trashed'", true
	case sqlcgen.FileStatusDeletionPending:
		return "'deletion_pending'", true
	default:
		return "", false
	}
}

func kindLiteral(kind sqlcgen.FileKind) (string, bool) {
	switch kind {
	case sqlcgen.FileKindFile:
		return "'file'", true
	case sqlcgen.FileKindFolder:
		return "'folder'", true
	default:
		return "", false
	}
}

// listDynamic builds a planner-optimal query tailored to the active filters,
// scope, sort, and keyset cursor in in. Every unused branch is omitted so
// PostgreSQL can match partial and ordered indexes without sequential scans,
// IS NOT DISTINCT FROM, CASE-wrapped ORDER BYs, or correlated cursor subqueries.
func (s *Service) listDynamic(ctx context.Context, in ListInput) ([]*sqlcgen.File, error) {
	if in.SearchType != "text" && in.SearchType != "regex" {
		return nil, ErrInvalidParent
	}
	if in.Sort != "name" && in.Sort != "updatedAt" && in.Sort != "size" && in.Sort != "id" {
		return nil, ErrInvalidParent
	}
	if in.Order != "asc" && in.Order != "desc" {
		return nil, ErrInvalidParent
	}
	if in.UpdatedAfter != nil && in.UpdatedBefore != nil && !in.UpdatedAfter.Before(*in.UpdatedBefore) {
		return nil, ErrInvalidParent
	}
	for _, category := range in.Categories {
		if _, ok := validCategories[category]; !ok {
			return nil, ErrInvalidParent
		}
	}
	statusLit, ok := statusLiteral(in.Status)
	if !ok {
		return nil, ErrInvalidParent
	}
	effectiveKind := in.Kind
	if effectiveKind == nil && categoryExcludesFolders(in.Categories) {
		k := sqlcgen.FileKindFile
		effectiveKind = &k
	}
	var kindLit string
	if effectiveKind != nil {
		kindLit, ok = kindLiteral(*effectiveKind)
		if !ok {
			return nil, ErrInvalidParent
		}
	}

	var search string
	if value := strings.TrimSpace(in.Search); value != "" {
		if in.SearchType == "regex" {
			if _, err := regexp.Compile(value); err != nil {
				return nil, ErrInvalidParent
			}
		}
		search = value
	}

	var afterName *string
	var afterUpdatedAt *time.Time
	var afterSize *int64
	if in.AfterID != nil && in.Sort != "id" {
		value := in.AfterValue
		if value == "" {
			value = in.AfterName
		}
		switch in.Sort {
		case "name":
			afterName = &value
		case "updatedAt":
			parsed, err := time.Parse(time.RFC3339Nano, value)
			if err != nil {
				return nil, ErrInvalidParent
			}
			afterUpdatedAt = &parsed
		case "size":
			parsed, err := strconv.ParseInt(value, 10, 64)
			if err != nil {
				return nil, ErrInvalidParent
			}
			afterSize = &parsed
		}
	}

	// Resolve cursor kind/name via a single primary-key lookup when needed so
	// the main query contains no correlated cursor subqueries.
	var cursorIsFolder bool
	var cursorFolderName string
	if in.AfterID != nil {
		switch {
		case effectiveKind != nil && *effectiveKind == sqlcgen.FileKindFile:
			cursorIsFolder = false
		case effectiveKind != nil && *effectiveKind == sqlcgen.FileKindFolder:
			cursorIsFolder = true
			if afterName != nil && *afterName != "" {
				cursorFolderName = *afterName
			} else {
				cursorRow, err := s.queries.GetFileForUser(ctx, sqlcgen.GetFileForUserParams{
					FileID: dbtypes.UUID(*in.AfterID),
					UserID: in.UserID,
				})
				if errors.Is(err, pgx.ErrNoRows) {
					return []*sqlcgen.File{}, nil
				}
				if err != nil {
					return nil, fmt.Errorf("load list cursor: %w", err)
				}
				cursorFolderName = cursorRow.Name
			}
		default:
			cursorRow, err := s.queries.GetFileForUser(ctx, sqlcgen.GetFileForUserParams{
				FileID: dbtypes.UUID(*in.AfterID),
				UserID: in.UserID,
			})
			if errors.Is(err, pgx.ErrNoRows) {
				return []*sqlcgen.File{}, nil
			}
			if err != nil {
				return nil, fmt.Errorf("load list cursor: %w", err)
			}
			cursorIsFolder = cursorRow.Kind == sqlcgen.FileKindFolder
			if cursorIsFolder {
				cursorFolderName = cursorRow.Name
			}
		}
	}

	filesTable := sqlcgen.QualifiedName("files")
	bookmarksTable := sqlcgen.QualifiedName("file_bookmarks")
	naturalNameCollation := sqlcgen.QualifiedName("natural_name")
	fileCategoryFn := sqlcgen.QualifiedName("file_category")

	var b sqlBuilder
	b.buf.WriteString("-- name: ListFiles :many\n")

	userArg := b.arg(in.UserID)

	if in.Scope == "recursive" && in.ScopeFolderID != nil {
		scopeFolderArg := b.arg(dbtypes.UUID(*in.ScopeFolderID))
		fmt.Fprintf(&b.buf, `WITH RECURSIVE scope_folders AS (
  SELECT selected.id
  FROM %s selected
  WHERE selected.id = %s
    AND selected.user_id = %s
    AND selected.kind = 'folder'
    AND selected.status = 'active'
  UNION ALL
  SELECT child.id
  FROM %s child
  JOIN scope_folders parent ON child.parent_id = parent.id
  WHERE child.user_id = %s
    AND child.kind = 'folder'
)
`, filesTable, scopeFolderArg, userArg, filesTable, userArg)
	}

	fmt.Fprintf(&b.buf, "SELECT %s\nFROM %s f\nWHERE f.user_id = %s\n  AND f.status = %s\n",
		fileSelectColumns, filesTable, userArg, statusLit)

	switch in.Scope {
	case "folder":
		if in.Status == sqlcgen.FileStatusTrashed && in.ParentID == nil {
			fmt.Fprintf(&b.buf, `  AND (
    f.parent_id IS NULL
    OR NOT EXISTS (
      SELECT 1
      FROM %s parent
      WHERE parent.id = f.parent_id
        AND parent.user_id = f.user_id
        AND parent.status = 'trashed'
    )
  )
`, filesTable)
		} else if in.ParentID != nil {
			fmt.Fprintf(&b.buf, "  AND f.parent_id = %s\n", b.arg(dbtypes.UUID(*in.ParentID)))
		} else {
			b.buf.WriteString("  AND f.parent_id IS NULL\n")
		}
	case "recursive":
		if in.ScopeFolderID != nil {
			b.buf.WriteString("  AND f.parent_id IN (SELECT id FROM scope_folders)\n")
		}
	case "drive":
		// Whole-drive listing: user_id + status already restrict the rows.
	}

	if effectiveKind != nil {
		fmt.Fprintf(&b.buf, "  AND f.kind = %s\n", kindLit)
	}

	if in.Bookmarked {
		fmt.Fprintf(&b.buf, `  AND EXISTS (
    SELECT 1
    FROM %s bookmark
    WHERE bookmark.user_id = f.user_id
      AND bookmark.file_id = f.id
  )
`, bookmarksTable)
	}

	if in.Encrypted != nil {
		fmt.Fprintf(&b.buf, "  AND f.encryption = %s\n", b.arg(*in.Encrypted))
	}

	if search != "" {
		if in.SearchType == "regex" {
			fmt.Fprintf(&b.buf, "  AND f.name ~* %s\n", b.arg(search))
		} else {
			tokens := strings.Fields(search)
			if len(tokens) <= 1 {
				term := search
				if len(tokens) == 1 {
					term = tokens[0]
				}
				fmt.Fprintf(&b.buf, "  AND (f.name %% %s OR f.name ILIKE %s)\n",
					b.arg(term), b.arg("%"+term+"%"))
			} else {
				// Sort longest token first so pg_trgm intersects the most
				// selective trigram bitmap first without regexp_split_to_table.
				sort.SliceStable(tokens, func(i, j int) bool {
					return len(tokens[i]) > len(tokens[j])
				})
				for _, tok := range tokens {
					fmt.Fprintf(&b.buf, "  AND f.name ILIKE %s\n", b.arg("%"+tok+"%"))
				}
			}
		}
	}

	if len(in.Categories) > 0 {
		fmt.Fprintf(&b.buf, "  AND %s(f.kind, f.mime_type, f.name) = ANY(%s::text[])\n", fileCategoryFn, b.arg(in.Categories))
	}

	if in.UpdatedAfter != nil {
		fmt.Fprintf(&b.buf, "  AND f.updated_at >= %s\n", b.arg(dbtypes.Time(*in.UpdatedAfter)))
	}
	if in.UpdatedBefore != nil {
		fmt.Fprintf(&b.buf, "  AND f.updated_at < %s\n", b.arg(dbtypes.Time(*in.UpdatedBefore)))
	}

	// Keyset cursor predicate.
	if in.AfterID != nil {
		afterIDArg := b.arg(dbtypes.UUID(*in.AfterID))
		op := ">"
		if in.Order == "desc" {
			op = "<"
		}
		switch {
		case effectiveKind != nil && *effectiveKind == sqlcgen.FileKindFolder:
			fmt.Fprintf(&b.buf, "  AND (f.name COLLATE %s, f.id) > (%s::text COLLATE %s, %s)\n",
				naturalNameCollation, b.arg(cursorFolderName), naturalNameCollation, afterIDArg)
		case effectiveKind != nil && *effectiveKind == sqlcgen.FileKindFile:
			writeFileCursorPredicate(&b, in.Sort, op, naturalNameCollation, afterIDArg, afterName, afterUpdatedAt, afterSize)
		case in.Sort == "name" && in.Order == "asc":
			// Matches files_active_child_list_idx / files_active_root_list_idx as a single B-tree seek.
			cursorName := cursorFolderName
			if !cursorIsFolder && afterName != nil {
				cursorName = *afterName
			}
			fmt.Fprintf(&b.buf, "  AND ((f.kind <> 'folder'), f.name COLLATE %s, f.id) > (%s::boolean, %s::text COLLATE %s, %s)\n",
				naturalNameCollation, b.arg(!cursorIsFolder), b.arg(cursorName), naturalNameCollation, afterIDArg)
		case cursorIsFolder:
			fmt.Fprintf(&b.buf, "  AND (f.kind <> 'folder' OR (f.name COLLATE %s, f.id) > (%s::text COLLATE %s, %s))\n",
				naturalNameCollation, b.arg(cursorFolderName), naturalNameCollation, afterIDArg)
		default:
			b.buf.WriteString("  AND f.kind <> 'folder'\n")
			writeFileCursorPredicate(&b, in.Sort, op, naturalNameCollation, afterIDArg, afterName, afterUpdatedAt, afterSize)
		}
	}

	// ORDER BY matching the optimal index when available.
	dir := "ASC"
	if in.Order == "desc" {
		dir = "DESC"
	}
	switch {
	case effectiveKind != nil && *effectiveKind == sqlcgen.FileKindFolder:
		fmt.Fprintf(&b.buf, "ORDER BY f.name COLLATE %s ASC, f.id ASC\n", naturalNameCollation)
	case effectiveKind != nil && *effectiveKind == sqlcgen.FileKindFile:
		writeFileOrderBy(&b, in.Sort, dir, naturalNameCollation)
	case in.Sort == "name" && in.Order == "asc":
		fmt.Fprintf(&b.buf, "ORDER BY (f.kind <> 'folder'), f.name COLLATE %s ASC, f.id ASC\n", naturalNameCollation)
	default:
		fmt.Fprintf(&b.buf, "ORDER BY (f.kind <> 'folder'), CASE WHEN f.kind = 'folder' THEN f.name END COLLATE %s ASC, CASE WHEN f.kind = 'folder' THEN f.id END ASC, ", naturalNameCollation)
		writeSecondaryOrderByExpr(&b, in.Sort, dir, naturalNameCollation)
		b.buf.WriteString("\n")
	}

	fmt.Fprintf(&b.buf, "LIMIT %s\n", b.arg(in.Limit))

	rows, err := s.pool.Query(ctx, b.buf.String(), b.args...)
	if err != nil {
		return nil, fmt.Errorf("list files: %w", err)
	}
	defer rows.Close()

	items := []*sqlcgen.File{}
	for rows.Next() {
		var item sqlcgen.File
		if err := rows.Scan(
			&item.ID,
			&item.UserID,
			&item.ParentID,
			&item.Name,
			&item.Kind,
			&item.MimeType,
			&item.Size,
			&item.HashAlgorithm,
			&item.HashValue,
			&item.Encryption,
			&item.EncryptionKeyVersion,
			&item.Status,
			&item.ModTime,
			&item.Generation,
			&item.CreatedAt,
			&item.UpdatedAt,
			&item.DeletedAt,
		); err != nil {
			return nil, fmt.Errorf("scan listed file: %w", err)
		}
		items = append(items, &item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate listed files: %w", err)
	}
	return items, nil
}

func writeFileCursorPredicate(b *sqlBuilder, sortBy, op, naturalNameCollation, afterIDArg string, afterName *string, afterUpdatedAt *time.Time, afterSize *int64) {
	switch sortBy {
	case "name":
		if afterName != nil {
			fmt.Fprintf(&b.buf, "  AND (f.name COLLATE %s, f.id) %s (%s::text COLLATE %s, %s)\n",
				naturalNameCollation, op, b.arg(*afterName), naturalNameCollation, afterIDArg)
		}
	case "updatedAt":
		if afterUpdatedAt != nil {
			fmt.Fprintf(&b.buf, "  AND (f.updated_at, f.id) %s (%s, %s)\n",
				op, b.arg(dbtypes.Time(*afterUpdatedAt)), afterIDArg)
		}
	case "size":
		if afterSize != nil {
			fmt.Fprintf(&b.buf, "  AND (COALESCE(f.size, -1), f.id) %s (%s::bigint, %s)\n",
				op, b.arg(*afterSize), afterIDArg)
		}
	case "id":
		fmt.Fprintf(&b.buf, "  AND f.id %s %s\n", op, afterIDArg)
	}
}

func writeFileOrderBy(b *sqlBuilder, sortBy, dir, naturalNameCollation string) {
	b.buf.WriteString("ORDER BY ")
	writeSecondaryOrderByExpr(b, sortBy, dir, naturalNameCollation)
	b.buf.WriteString("\n")
}

func writeSecondaryOrderByExpr(b *sqlBuilder, sortBy, dir, naturalNameCollation string) {
	switch sortBy {
	case "name":
		fmt.Fprintf(&b.buf, "f.name COLLATE %s %s, f.id %s", naturalNameCollation, dir, dir)
	case "updatedAt":
		fmt.Fprintf(&b.buf, "f.updated_at %s, f.id %s", dir, dir)
	case "size":
		fmt.Fprintf(&b.buf, "COALESCE(f.size, -1) %s, f.id %s", dir, dir)
	case "id":
		fmt.Fprintf(&b.buf, "f.id %s", dir)
	}
}

// unused guard to keep uuid import used if needed
var _ = uuid.Nil
