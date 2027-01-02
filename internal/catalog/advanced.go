package catalog

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/dbtypes"
)

var validCategories = map[string]struct{}{
	"archive": {}, "audio": {}, "document": {}, "image": {}, "video": {}, "other": {},
}

// ResolveFolderPath resolves a slash-separated folder path below rootID. A nil
// rootID means the user's drive root; an empty path returns rootID unchanged.
func (s *Service) ResolveFolderPath(ctx context.Context, userID int64, rootID *uuid.UUID, rawPath string) (*uuid.UUID, error) {
	if userID <= 0 {
		return nil, ErrInvalidOwner
	}
	path := strings.Trim(strings.TrimSpace(rawPath), "/")
	if path == "" {
		if rootID == nil {
			return nil, nil
		}
		copyID := *rootID
		return &copyID, nil
	}
	if strings.Contains(path, "\\") {
		return nil, ErrInvalidParent
	}
	current := rootID
	for component := range strings.SplitSeq(path, "/") {
		if component == "" || component == "." || component == ".." {
			return nil, ErrInvalidParent
		}
		id, err := s.queries.ResolveActiveChildFolder(ctx, sqlcgen.ResolveActiveChildFolderParams{
			UserID: userID, ParentID: dbtypes.OptionalUUID(current), Name: component,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrInvalidParent
		}
		if err != nil {
			return nil, fmt.Errorf("resolve folder path: %w", err)
		}
		resolved, ok := dbtypes.GoogleUUID(id)
		if !ok {
			return nil, ErrInvalidParent
		}
		current = &resolved
	}
	return current, nil
}

// EnsureFolderPath resolves a slash-separated folder path and creates missing folders.
func (s *Service) EnsureFolderPath(ctx context.Context, userID int64, rootID *uuid.UUID, rawPath string) (*uuid.UUID, error) {
	if userID <= 0 {
		return nil, ErrInvalidOwner
	}
	path := strings.Trim(strings.TrimSpace(rawPath), "/")
	if path == "" {
		if rootID == nil {
			return nil, nil
		}
		copyID := *rootID
		return &copyID, nil
	}
	if strings.Contains(path, "\\") {
		return nil, ErrInvalidParent
	}
	components := strings.Split(path, "/")
	for _, component := range components {
		if component == "" || component == "." || component == ".." {
			return nil, ErrInvalidParent
		}
	}

	current := rootID
	for _, component := range components {
		id, err := s.queries.ResolveActiveChildFolder(ctx, sqlcgen.ResolveActiveChildFolderParams{
			UserID: userID, ParentID: dbtypes.OptionalUUID(current), Name: component,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			folder, createErr := s.CreateFolder(ctx, CreateFolderInput{UserID: userID, ParentID: current, Name: component})
			if errors.Is(createErr, ErrConflict) {
				id, err = s.queries.ResolveActiveChildFolder(ctx, sqlcgen.ResolveActiveChildFolderParams{
					UserID: userID, ParentID: dbtypes.OptionalUUID(current), Name: component,
				})
			} else if createErr != nil {
				return nil, createErr
			} else {
				id = folder.ID
				err = nil
			}
		}
		if err != nil {
			return nil, fmt.Errorf("ensure folder path: %w", err)
		}
		resolved, ok := dbtypes.GoogleUUID(id)
		if !ok {
			return nil, ErrInvalidParent
		}
		current = &resolved
	}
	return current, nil
}

func lockActiveDestinationEntries(ctx context.Context, queries *sqlcgen.Queries, userID int64, parentID *uuid.UUID) ([]*sqlcgen.LockActiveDestinationEntriesRow, error) {
	if parentID != nil {
		return queries.LockActiveDestinationEntries(ctx, sqlcgen.LockActiveDestinationEntriesParams{
			UserID:   userID,
			ParentID: dbtypes.UUID(*parentID),
		})
	}
	rootRows, err := queries.LockActiveRootDestinationEntries(ctx, userID)
	if err != nil {
		return nil, err
	}
	entries := make([]*sqlcgen.LockActiveDestinationEntriesRow, len(rootRows))
	for i, row := range rootRows {
		entries[i] = &sqlcgen.LockActiveDestinationEntriesRow{
			ID:   row.ID,
			Name: row.Name,
		}
	}
	return entries, nil
}

// ParentPaths returns display paths for listed IDs with one batched database query.
func (s *Service) ParentPaths(ctx context.Context, userID int64, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	paths := make(map[uuid.UUID]string, len(ids))
	if len(ids) == 0 {
		return paths, nil
	}
	fileIDs := make([]pgtype.UUID, len(ids))
	for i, id := range ids {
		fileIDs[i] = dbtypes.UUID(id)
	}
	rows, err := s.queries.ListFileParentPaths(ctx, sqlcgen.ListFileParentPathsParams{UserID: userID, FileIds: fileIDs})
	if err != nil {
		return nil, fmt.Errorf("list file parent paths: %w", err)
	}
	for _, row := range rows {
		id, ok := dbtypes.GoogleUUID(row.FileID)
		if !ok {
			continue
		}
		paths[id] = row.ParentPath
	}
	return paths, nil
}

func FileCursorValue(file *sqlcgen.File, sortBy string) string {
	if file == nil {
		return ""
	}
	switch sortBy {
	case "updatedAt":
		return file.UpdatedAt.Time.UTC().Format(time.RFC3339Nano)
	case "size":
		if file.Size.Valid {
			return strconv.FormatInt(file.Size.Int64, 10)
		}
		return "-1"
	case "id":
		if id, ok := dbtypes.GoogleUUID(file.ID); ok {
			return id.String()
		}
		return ""
	default:
		return file.Name
	}
}

type CategoryStatistic struct {
	Category   string
	TotalFiles int64
	TotalSize  int64
}

func (s *Service) CategoryStatistics(ctx context.Context, userID int64) ([]CategoryStatistic, error) {
	if userID <= 0 {
		return nil, ErrInvalidOwner
	}
	rows, err := s.queries.ListFileCategoryStatistics(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("file category statistics: %w", err)
	}
	items := make([]CategoryStatistic, 0, len(rows))
	for _, row := range rows {
		items = append(items, CategoryStatistic{
			Category: row.Category, TotalFiles: row.TotalFiles, TotalSize: row.TotalSize,
		})
	}
	return items, nil
}

type DriveStatistic struct {
	TotalFiles   int64
	TotalFolders int64
	TotalBytes   int64
	TrashedFiles int64
	ActiveShares int64
	OpenUploads  int64
}

func (s *Service) DriveStatistics(ctx context.Context, userID int64) (DriveStatistic, error) {
	if userID <= 0 {
		return DriveStatistic{}, ErrInvalidOwner
	}
	row, err := s.queries.GetDriveStatistics(ctx, userID)
	if err != nil {
		return DriveStatistic{}, fmt.Errorf("drive statistics: %w", err)
	}
	return DriveStatistic{
		TotalFiles: row.TotalFiles, TotalFolders: row.TotalFolders, TotalBytes: row.TotalBytes,
		TrashedFiles: row.TrashedFiles, ActiveShares: row.ActiveShares, OpenUploads: row.OpenUploads,
	}, nil
}
