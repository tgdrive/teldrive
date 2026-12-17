//go:build integration

package migrations_test

import (
	"context"
	"strings"
	"testing"

	"github.com/tgdrive/teldrive/v2/db/migrations"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

func TestRecentFilesIndexSupportsDriveWideRecentQuery(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()

	if _, err := db.Pool.Exec(ctx, "DROP INDEX files_recent_updated_idx"); err != nil {
		t.Fatal(err)
	}
	migration, err := migrations.Files.ReadFile("000017_files_recent_updated_idx.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.Split(strings.Split(string(migration), "-- +goose Up")[1], "-- +goose Down")[0]
	if _, err := db.Pool.Exec(ctx, strings.ReplaceAll(up, "/* TEMPLATE: schema */", "")); err != nil {
		t.Fatal(err)
	}

	var definition string
	if err := db.Pool.QueryRow(ctx, `
SELECT indexdef FROM pg_indexes WHERE indexname = 'files_recent_updated_idx'`).
		Scan(&definition); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"(user_id, status, kind, updated_at DESC, id)",
		"WHERE (status = 'active'::file_status)",
	} {
		if !strings.Contains(definition, want) {
			t.Fatalf("recent files index definition = %q, missing %q", definition, want)
		}
	}

	if _, err := db.Pool.Exec(ctx, `
INSERT INTO users(user_id) VALUES (1001);
INSERT INTO files (user_id, name, kind, mime_type, size, status, mod_time, updated_at)
SELECT 1001, 'recent-' || g, 'file', 'text/plain', 1, 'active', now(),
       now() - make_interval(mins => g)
FROM generate_series(1, 20000) AS g;
ANALYZE files`); err != nil {
		t.Fatal(err)
	}

	var plan strings.Builder
	rows, err := db.Pool.Query(ctx, `
EXPLAIN SELECT id FROM files
WHERE user_id = 1001 AND status = 'active' AND kind = 'file'
  AND updated_at >= now() - interval '30 days'
ORDER BY updated_at DESC, id DESC
LIMIT 100`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(line)
		plan.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.String(), "files_recent_updated_idx") {
		t.Fatalf("recent files query did not use files_recent_updated_idx:\n%s", plan.String())
	}
}
