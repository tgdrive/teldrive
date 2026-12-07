package catalog

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/dbtypes"
)

// moveAndMerge runs entirely inside the caller's transaction. Folder collisions
// retain the destination's identity; only colliding files are replaced, through
// Trash so that replacement remains recoverable.
func moveAndMerge(ctx context.Context, queries *sqlcgen.Queries, userID int64, source *sqlcgen.File, parentID *uuid.UUID, policy string, requested map[uuid.UUID]struct{}, destinations map[uuid.UUID]map[string]uuid.UUID, invalidated *[]uuid.UUID, depth int) (*sqlcgen.File, error) {
	if depth > 256 {
		return nil, ErrConflict
	}
	sourceID, ok := fileUUID(source)
	if !ok {
		return nil, ErrNotFound
	}
	parentKey := uuid.Nil
	if parentID != nil {
		parentKey = *parentID
	}
	names, loaded := destinations[parentKey]
	if !loaded {
		if err := queries.AcquireAdvisoryTransactionLock(ctx, catalogDestinationLockID(userID, parentID)); err != nil {
			return nil, err
		}
		entries, err := queries.LockActiveDestinationEntries(ctx, sqlcgen.LockActiveDestinationEntriesParams{
			UserID: userID, ParentID: dbtypes.OptionalUUID(parentID),
		})
		if err != nil {
			return nil, err
		}
		// Read each destination namespace once, not once per incoming file.
		names = make(map[string]uuid.UUID, len(entries))
		for _, entry := range entries {
			id, ok := dbtypes.GoogleUUID(entry.ID)
			if !ok {
				return nil, ErrNotFound
			}
			names[entry.Name] = id
		}
		destinations[parentKey] = names
	}
	var destination *sqlcgen.File
	if id, exists := names[source.Name]; exists {
		if id == sourceID {
			return source, nil
		}
		if _, moving := requested[id]; moving {
			return nil, ErrConflict
		}
		rows, err := queries.LockActiveFiles(ctx, sqlcgen.LockActiveFilesParams{
			UserID: userID, FileIds: pgUUIDs([]uuid.UUID{id}),
		})
		if err != nil {
			return nil, err
		}
		if len(rows) != 1 {
			return nil, ErrConflict
		}
		destination = rows[0]
	}
	if destination != nil {
		if source.Kind != destination.Kind {
			// A file/folder collision must never implicitly delete either tree.
			return nil, ErrConflict
		}
		destinationID, _ := fileUUID(destination)
		if source.Kind == sqlcgen.FileKindFolder {
			ancestors, err := queries.ListFileAncestorIDs(ctx, sqlcgen.ListFileAncestorIDsParams{
				UserID: userID, FileID: dbtypes.UUID(sourceID),
			})
			if err != nil {
				return nil, err
			}
			for _, ancestor := range ancestors {
				id, ok := dbtypes.GoogleUUID(ancestor)
				if ok && id == destinationID {
					return nil, ErrCycle
				}
			}
			children, err := queries.LockActiveDestinationEntries(ctx, sqlcgen.LockActiveDestinationEntriesParams{
				UserID: userID, ParentID: dbtypes.UUID(sourceID),
			})
			if err != nil {
				return nil, err
			}
			childIDs := make([]uuid.UUID, 0, len(children))
			for _, child := range children {
				id, ok := dbtypes.GoogleUUID(child.ID)
				if !ok {
					return nil, ErrNotFound
				}
				childIDs = append(childIDs, id)
			}
			locked, err := queries.LockActiveFiles(ctx, sqlcgen.LockActiveFilesParams{
				UserID: userID, FileIds: pgUUIDs(childIDs),
			})
			if err != nil {
				return nil, err
			}
			if len(locked) != len(childIDs) {
				return nil, ErrConflict
			}
			for _, child := range locked {
				if _, err := moveAndMerge(ctx, queries, userID, child, &destinationID, policy, requested, destinations, invalidated, depth+1); err != nil {
					return nil, err
				}
			}
			remaining, err := queries.LockActiveDestinationEntries(ctx, sqlcgen.LockActiveDestinationEntriesParams{
				UserID: userID, ParentID: dbtypes.UUID(sourceID),
			})
			if err != nil {
				return nil, err
			}
			if len(remaining) > 0 {
				// Skipped files (and their containing folders) stay at source.
				return destination, nil
			}
			// All active children have moved successfully. Retire only the now
			// empty source folder, preserving the destination and its shares.
			if err := trashMergeEntry(ctx, queries, userID, sourceID); err != nil {
				return nil, err
			}
			*invalidated = append(*invalidated, sourceID, destinationID)
			return destination, nil
		}
		if policy == "skip" {
			return source, nil
		}
		if err := trashMergeEntry(ctx, queries, userID, destinationID); err != nil {
			return nil, err
		}
		*invalidated = append(*invalidated, destinationID)
	}
	rows, err := queries.MoveFilesWithNames(ctx, sqlcgen.MoveFilesWithNamesParams{
		UserID: userID, ParentID: dbtypes.OptionalUUID(parentID),
		FileIds: pgUUIDs([]uuid.UUID{sourceID}), Names: []string{source.Name},
	})
	if err != nil {
		return nil, classifyWriteError("move merged entry", err)
	}
	if len(rows) != 1 {
		return nil, ErrNotFound
	}
	names[source.Name] = sourceID
	*invalidated = append(*invalidated, sourceID)
	return rows[0], nil
}

func trashMergeEntry(ctx context.Context, queries *sqlcgen.Queries, userID int64, id uuid.UUID) error {
	if _, err := queries.TrashFileSubtrees(ctx, sqlcgen.TrashFileSubtreesParams{
		UserID: userID, FileIds: pgUUIDs([]uuid.UUID{id}),
	}); err != nil {
		return fmt.Errorf("trash replaced entry: %w", err)
	}
	return queries.RevokeSharesForFileSubtrees(ctx, sqlcgen.RevokeSharesForFileSubtreesParams{
		UserID: userID, FileIds: pgUUIDs([]uuid.UUID{id}),
	})
}
