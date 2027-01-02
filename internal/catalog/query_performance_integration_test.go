//go:build integration

package catalog_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/tgdrive/teldrive/v2/internal/catalog"
	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/dbtypes"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

func explainPlan(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string, args ...any) string {
	t.Helper()
	rows, err := pool.Query(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+query, args...)
	if err != nil {
		t.Fatalf("explain query failed: %v\nSQL:\n%s", err, query)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line + "\n")
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return plan.String()
}

func TestListFilesUsesTargetedIndexesWithoutSeqScanOrSort(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUser(t, db.Pool, 1001)

	folderID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO files (id, user_id, name, kind, size, encryption, status, mod_time)
VALUES ($1, 1001, 'target-folder', 'folder', 0, false, 'active', now())`, folderID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO files (id, user_id, parent_id, name, kind, size, encryption, status, mod_time, updated_at)
SELECT gen_random_uuid(), 1001, $1, 'child-' || lpad(i::text, 5, '0') || '.bin', 'file', i, false, 'active', now(), now() - (i * interval '1 second')
FROM generate_series(1, 2000) i`, folderID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO files (id, user_id, parent_id, name, kind, size, encryption, status, mod_time, updated_at)
SELECT gen_random_uuid(), 1001, NULL, 'root-' || lpad(i::text, 5, '0') || '.bin', 'file', i, false, 'active', now(), now() - (i * interval '1 second')
FROM generate_series(1, 2000) i`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `VACUUM ANALYZE files`); err != nil {
		t.Fatal(err)
	}

	probe := &searchQueryProbe{}
	cfg := db.Pool.Config()
	cfg.ConnConfig.Tracer = probe
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()

	svc := catalog.NewService(pool, nil)

	t.Run("active child listing page 1 and page 2", func(t *testing.T) {
		page1, err := svc.List(ctx, catalog.ListInput{
			UserID:   1001,
			Scope:    "folder",
			ParentID: &folderID,
			Limit:    25,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(page1) != 25 {
			t.Fatalf("got %d rows, want 25", len(page1))
		}
		plan1 := explainPlan(t, ctx, db.Pool, probe.sql, probe.args...)
		t.Log(plan1)
		if !strings.Contains(plan1, "files_active_child_list_idx") {
			t.Fatalf("expected files_active_child_list_idx in plan:\n%s", plan1)
		}
		if strings.Contains(plan1, "Seq Scan on files") {
			t.Fatalf("unexpected Seq Scan in plan:\n%s", plan1)
		}
		if strings.Contains(plan1, "Sort") {
			t.Fatalf("unexpected Sort in plan:\n%s", plan1)
		}

		last := page1[len(page1)-1]
		lastID, _ := dbtypes.GoogleUUID(last.ID)
		page2, err := svc.List(ctx, catalog.ListInput{
			UserID:    1001,
			Scope:     "folder",
			ParentID:  &folderID,
			AfterName: last.Name,
			AfterID:   &lastID,
			Limit:     25,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(page2) != 25 {
			t.Fatalf("got %d rows on page 2, want 25", len(page2))
		}
		plan2 := explainPlan(t, ctx, db.Pool, probe.sql, probe.args...)
		t.Log(plan2)
		if !strings.Contains(plan2, "files_active_child_list_idx") {
			t.Fatalf("expected files_active_child_list_idx in page 2 plan:\n%s", plan2)
		}
		if strings.Contains(plan2, "Seq Scan on files") || strings.Contains(plan2, "Sort") {
			t.Fatalf("unexpected Seq Scan or Sort in page 2 plan:\n%s", plan2)
		}
	})

	t.Run("active root listing", func(t *testing.T) {
		items, err := svc.List(ctx, catalog.ListInput{
			UserID: 1001,
			Scope:  "folder",
			Limit:  25,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 25 {
			t.Fatalf("got %d rows, want 25", len(items))
		}
		plan := explainPlan(t, ctx, db.Pool, probe.sql, probe.args...)
		t.Log(plan)
		if !strings.Contains(plan, "files_active_root_list_idx") {
			t.Fatalf("expected files_active_root_list_idx in plan:\n%s", plan)
		}
		if strings.Contains(plan, "Seq Scan on files") || strings.Contains(plan, "Sort") {
			t.Fatalf("unexpected Seq Scan or Sort in root plan:\n%s", plan)
		}
	})

	t.Run("drive-wide recent files", func(t *testing.T) {
		fileKind := sqlcgen.FileKindFile
		items, err := svc.List(ctx, catalog.ListInput{
			UserID: 1001,
			Scope:  "drive",
			Kind:   &fileKind,
			Sort:   "updatedAt",
			Order:  "desc",
			Limit:  25,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(items) != 25 {
			t.Fatalf("got %d rows, want 25", len(items))
		}
		plan := explainPlan(t, ctx, db.Pool, probe.sql, probe.args...)
		t.Log(plan)
		if !strings.Contains(plan, "files_recent_updated_idx") {
			t.Fatalf("expected files_recent_updated_idx in plan:\n%s", plan)
		}
		if strings.Contains(plan, "Seq Scan on files") || strings.Contains(plan, "Sort") {
			t.Fatalf("unexpected Seq Scan or Sort in recent files plan:\n%s", plan)
		}
	})
}

func TestChannelPartCountsTriggerAndCountQueries(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUser(t, db.Pool, 1001)

	if _, err := db.Pool.Exec(ctx, `
INSERT INTO channels (channel_id, user_id, name, selected)
VALUES (10001, 1001, 'chan-1', true), (10002, 1001, 'chan-2', false);`); err != nil {
		t.Fatal(err)
	}

	queries := sqlcgen.New(db.Pool)

	// Empty channel starts at 0.
	got, err := queries.CountChannelStoredMessages(ctx, 10001)
	if err != nil || got != 0 {
		t.Fatalf("initial count = %d, err = %v; want 0", got, err)
	}

	// Bulk insert 500 parts across two files into channel 10001.
	file1 := uuid.New()
	file2 := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO files (id, user_id, name, kind, size, encryption, status, mod_time)
VALUES
  ($1, 1001, 'f1.bin', 'file', 100, false, 'active', now()),
  ($2, 1001, 'f2.bin', 'file', 100, false, 'active', now())`, file1, file2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO file_parts (file_id, part_no, channel_id, message_id, plain_size, stored_size)
SELECT $1, i, 10001, i, 10, 10 FROM generate_series(1, 300) i`, file1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO file_parts (file_id, part_no, channel_id, message_id, plain_size, stored_size)
SELECT $1, i, 10001, 300 + i, 10, 10 FROM generate_series(1, 200) i`, file2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `VACUUM ANALYZE file_parts`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `VACUUM ANALYZE channel_part_counts`); err != nil {
		t.Fatal(err)
	}

	got, err = queries.CountChannelStoredMessages(ctx, 10001)
	if err != nil || got != 500 {
		t.Fatalf("after insert count = %d, err = %v; want 500", got, err)
	}
	refs, err := queries.CountChannelReferences(ctx, 10001)
	if err != nil || refs != 500 {
		t.Fatalf("after insert refs = %d, err = %v; want 500", refs, err)
	}

	// In-flight upload_parts: one overlapping message_id (already in file_parts) and one new message_id.
	uploadID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO upload_sessions (id, user_id, name, expected_size, part_size, encryption, state, mod_time, expires_at)
VALUES ($1, 1001, 'u1.bin', 20, 10, false, 'open', now(), now() + interval '1 hour')`, uploadID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO upload_parts (upload_id, part_no, channel_id, message_id, plain_size, stored_size, state)
VALUES
  ($1, 1, 10001, 1, 10, 10, 'stored'),
  ($1, 2, 10001, 99999, 10, 10, 'stored')`, uploadID); err != nil {
		t.Fatal(err)
	}

	got, err = queries.CountChannelStoredMessages(ctx, 10001)
	if err != nil || got != 501 {
		t.Fatalf("with upload_parts count = %d, err = %v; want 501", got, err)
	}

	// Move file2 parts from channel 10001 to 10002 via UPDATE.
	if _, err := db.Pool.Exec(ctx, `UPDATE file_parts SET channel_id = 10002 WHERE file_id = $1`, file2); err != nil {
		t.Fatal(err)
	}
	got1, err := queries.CountChannelStoredMessages(ctx, 10001)
	if err != nil || got1 != 301 {
		t.Fatalf("channel 10001 after update = %d, err = %v; want 301", got1, err)
	}
	got2, err := queries.CountChannelStoredMessages(ctx, 10002)
	if err != nil || got2 != 200 {
		t.Fatalf("channel 10002 after update = %d, err = %v; want 200", got2, err)
	}

	// Cascade delete file2 -> channel 10002 drops back to 0.
	if _, err := db.Pool.Exec(ctx, `DELETE FROM files WHERE id = $1`, file2); err != nil {
		t.Fatal(err)
	}
	got2, err = queries.CountChannelStoredMessages(ctx, 10002)
	if err != nil || got2 != 0 {
		t.Fatalf("channel 10002 after cascade delete = %d, err = %v; want 0", got2, err)
	}
}

func TestFolderSizeRollupDoesNotEmitUserEvents(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUser(t, db.Pool, 1001)

	folderID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO files (id, user_id, name, kind, size, encryption, status, mod_time)
VALUES ($1, 1001, 'docs', 'folder', 0, false, 'active', now());`, folderID); err != nil {
		t.Fatal(err)
	}

	var before int64
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM user_events WHERE user_id = 1001`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	// Updating only folder size must NOT emit a user_events row.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET size = 12345 WHERE id = $1`, folderID); err != nil {
		t.Fatal(err)
	}
	var afterRollup int64
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM user_events WHERE user_id = 1001`).Scan(&afterRollup); err != nil {
		t.Fatal(err)
	}
	if afterRollup != before {
		t.Fatalf("folder size rollup emitted %d user_events rows, want 0", afterRollup-before)
	}

	// Renaming the folder MUST still emit a file.updated event.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET name = 'docs-renamed' WHERE id = $1`, folderID); err != nil {
		t.Fatal(err)
	}
	var afterRename int64
	if err := db.Pool.QueryRow(ctx, `SELECT count(*) FROM user_events WHERE user_id = 1001`).Scan(&afterRename); err != nil {
		t.Fatal(err)
	}
	if afterRename != before+1 {
		t.Fatalf("folder rename emitted %d user_events rows, want 1", afterRename-before)
	}
}

func TestRiverJobUserIDIndexExists(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()

	var exists bool
	if err := db.Pool.QueryRow(ctx, `
SELECT EXISTS (
  SELECT 1
  FROM pg_indexes
  WHERE indexname = 'river_job_user_id_idx'
)`).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("expected river_job_user_id_idx to exist after Migrate")
	}
}

func TestUserChannelStorageStatsTriggers(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUser(t, db.Pool, 1001)

	if _, err := db.Pool.Exec(ctx, `
INSERT INTO channels (channel_id, user_id, name, selected)
VALUES (10001, 1001, 'chan-1', true), (10002, 1001, 'chan-2', false)`); err != nil {
		t.Fatal(err)
	}

	svc := catalog.NewService(db.Pool, nil)
	assertChan := func(label string, want1Parts, want1Bytes, want2Parts, want2Bytes int64) {
		t.Helper()
		dashboard, err := svc.StorageDashboard(ctx, 1001)
		if err != nil {
			t.Fatalf("%s: StorageDashboard: %v", label, err)
		}
		got := map[int64][2]int64{}
		for _, r := range dashboard.Channels {
			got[r.ChannelID] = [2]int64{r.PartCount, r.StoredBytes}
		}
		if got[10001] != [2]int64{want1Parts, want1Bytes} || got[10002] != [2]int64{want2Parts, want2Bytes} {
			t.Fatalf("%s: got ch1=%v ch2=%v, want ch1=[%d %d] ch2=[%d %d]",
				label, got[10001], got[10002], want1Parts, want1Bytes, want2Parts, want2Bytes)
		}
	}

	file1 := uuid.New()
	file2 := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO files (id, user_id, name, kind, size, encryption, status, mod_time)
VALUES
  ($1, 1001, 'a.bin', 'file', 300, false, 'active', now()),
  ($2, 1001, 'b.bin', 'file', 200, false, 'active', now())`, file1, file2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO file_parts (file_id, part_no, channel_id, message_id, plain_size, stored_size)
VALUES
  ($1, 1, 10001, 1, 100, 120),
  ($1, 2, 10001, 2, 200, 220),
  ($2, 1, 10002, 3, 200, NULL)`, file1, file2); err != nil {
		t.Fatal(err)
	}
	assertChan("after insert", 2, 340, 1, 0)

	// Backfill stored_size on file2.
	if _, err := db.Pool.Exec(ctx, `UPDATE file_parts SET stored_size = 250 WHERE file_id = $1`, file2); err != nil {
		t.Fatal(err)
	}
	assertChan("after backfill", 2, 340, 1, 250)

	// Trash file1 -> subtracted from active channel stats.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET status = 'trashed', deleted_at = now() WHERE id = $1`, file1); err != nil {
		t.Fatal(err)
	}
	assertChan("after trash file1", 0, 0, 1, 250)

	// Restore file1 -> added back.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET status = 'active', deleted_at = NULL WHERE id = $1`, file1); err != nil {
		t.Fatal(err)
	}
	assertChan("after restore file1", 2, 340, 1, 250)

	// Cascade delete active file1 (must subtract exactly once) and trashed file2 (must not double-subtract).
	if _, err := db.Pool.Exec(ctx, `DELETE FROM files WHERE id = $1`, file1); err != nil {
		t.Fatal(err)
	}
	assertChan("after cascade delete active file1", 0, 0, 1, 250)

	if _, err := db.Pool.Exec(ctx, `UPDATE files SET status = 'trashed', deleted_at = now() WHERE id = $1`, file2); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM files WHERE id = $1`, file2); err != nil {
		t.Fatal(err)
	}
	assertChan("after cascade delete trashed file2", 0, 0, 0, 0)
}

func TestUserCategoryStatsTriggers(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUser(t, db.Pool, 1001)

	queries := sqlcgen.New(db.Pool)
	assertCats := func(label string, want map[string][2]int64) {
		t.Helper()
		rows, err := queries.ListFileCategoryStatistics(ctx, 1001)
		if err != nil {
			t.Fatalf("%s: ListFileCategoryStatistics: %v", label, err)
		}
		got := map[string][2]int64{}
		for _, r := range rows {
			got[r.Category] = [2]int64{r.TotalFiles, r.TotalSize}
		}
		if len(got) != len(want) {
			t.Fatalf("%s: got %v, want %v", label, got, want)
		}
		for k, v := range want {
			if got[k] != v {
				t.Fatalf("%s: category %s got %v, want %v", label, k, got[k], v)
			}
		}
	}

	f1 := uuid.New()
	f2 := uuid.New()
	if _, err := db.Pool.Exec(ctx, `
INSERT INTO files (id, user_id, name, kind, mime_type, size, encryption, status, mod_time)
VALUES
  ($1, 1001, 'movie.mp4', 'file', 'video/mp4', 1000, false, 'active', now()),
  ($2, 1001, 'data.bin', 'file', 'application/octet-stream', 500, false, 'active', now())`, f1, f2); err != nil {
		t.Fatal(err)
	}
	assertCats("after insert", map[string][2]int64{"video": {1, 1000}, "other": {1, 500}})

	// Rename data.bin -> data.zip changes category from other -> archive.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET name = 'data.zip', size = 700 WHERE id = $1`, f2); err != nil {
		t.Fatal(err)
	}
	assertCats("after rename+resize", map[string][2]int64{"video": {1, 1000}, "archive": {1, 700}})

	// Trash f1 -> only archive remains active.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET status = 'trashed', deleted_at = now() WHERE id = $1`, f1); err != nil {
		t.Fatal(err)
	}
	assertCats("after trash", map[string][2]int64{"archive": {1, 700}})

	dashboard, err := catalog.NewService(db.Pool, nil).StorageDashboard(ctx, 1001)
	if err != nil {
		t.Fatal(err)
	}
	if dashboard.Summary.ActiveFiles != 1 || dashboard.Summary.LogicalBytes != 700 || dashboard.Summary.TrashedFiles != 1 || dashboard.Summary.TrashBytes != 1000 {
		t.Fatalf("unexpected dashboard summary: %+v", dashboard.Summary)
	}

	// Restore f1 and delete f2.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET status = 'active', deleted_at = NULL WHERE id = $1`, f1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM files WHERE id = $1`, f2); err != nil {
		t.Fatal(err)
	}
	assertCats("after restore+delete", map[string][2]int64{"video": {1, 1000}})
}

// Keep pgx import used if needed.
var _ = pgx.ErrNoRows
