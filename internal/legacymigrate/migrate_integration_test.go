//go:build integration

package legacymigrate_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/tgdrive/teldrive/v2/internal/bots"
	"github.com/tgdrive/teldrive/v2/internal/catalog"
	"github.com/tgdrive/teldrive/v2/internal/database"
	"github.com/tgdrive/teldrive/v2/internal/legacymigrate"
	"github.com/tgdrive/teldrive/v2/internal/secureblob"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

func TestMigrateIfNeededCopiesLegacyDatabase(t *testing.T) {
	for _, hasHash := range []bool{false, true} {
		for _, timestamps := range []string{"both", "created_only", "updated_only", "neither", "null"} {
			t.Run(fmt.Sprintf("hash_column=%v/timestamps=%s", hasHash, timestamps), func(t *testing.T) {
				testMigrateLegacyDatabase(t, hasHash, timestamps)
			})
		}
	}
}

func testMigrateLegacyDatabase(t *testing.T, hasHash bool, timestamps string) {
	t.Helper()
	ctx := context.Background()
	source := testpostgres.New(t)

	if _, err := source.Pool.Exec(ctx, `
DROP SCHEMA teldrive CASCADE;
CREATE SCHEMA teldrive;
CREATE TABLE IF NOT EXISTS public.goose_db_version(id integer);
CREATE TABLE teldrive.users (
    user_id bigint PRIMARY KEY, name text, user_name text NOT NULL,
    is_premium boolean NOT NULL, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL
);
CREATE TABLE teldrive.channels (
    channel_id bigint PRIMARY KEY, channel_name text NOT NULL, user_id bigint NOT NULL,
    selected boolean, created_at timestamptz NOT NULL
);
CREATE TABLE teldrive.bots (
    user_id bigint NOT NULL, token text NOT NULL, bot_id bigint NOT NULL,
    PRIMARY KEY(user_id, token)
);
CREATE TABLE teldrive.files (
    id uuid PRIMARY KEY, name text NOT NULL, type text NOT NULL, mime_type text NOT NULL,
    size bigint, user_id bigint NOT NULL, parent_id uuid, status text,
    channel_id bigint, parts jsonb, encrypted boolean NOT NULL DEFAULT false,
    hash text, created_at timestamptz NOT NULL, updated_at timestamptz NOT NULL
);
INSERT INTO teldrive.users VALUES
    (101, 'Owner', 'owner', true, now() - interval '1 hour', now() - interval '1 hour'),
    (102, 'User', 'user', false, now(), now());
INSERT INTO teldrive.channels VALUES (201, 'Channel', 101, true, now());
INSERT INTO teldrive.bots VALUES
    (101, '301:a-invalid', 301),
    (101, '301:b-valid', 301),
    (101, '301:legacy-zero', 0),
    (101, '302:legacy-zero', 0),
    (101, '303:legacy-zero', 0);
`); err != nil {
		t.Fatalf("seed legacy schema: %v", err)
	}
	syntheticRootID := uuid.New()
	folderID := uuid.New()
	fileID := uuid.New()
	rootFileID := uuid.New()
	if _, err := source.Pool.Exec(ctx, `
INSERT INTO teldrive.files(id,name,type,mime_type,size,user_id,parent_id,status,channel_id,parts,encrypted,created_at,updated_at)
VALUES
($1,'root','folder','drive/folder',NULL,101,NULL,'active',NULL,'[]',false,now(),now()),
($2,'Folder','folder','application/octet-stream',NULL,101,$1,'active',NULL,'[]',false,now(),now()),
($3,'File.bin','file','application/octet-stream',10,101,$2,'active',201,'[{"id":401}]',false,now(),now()),
($4,'Top-level empty.bin','file','application/octet-stream',0,101,$1,'active',NULL,'[]',false,now(),now())`, syntheticRootID, folderID, fileID, rootFileID); err != nil {
		t.Fatalf("seed legacy files: %v", err)
	}
	const legacyHash = "legacy-file-hash"
	if hasHash {
		if _, err := source.Pool.Exec(ctx, `UPDATE teldrive.files SET hash=$1 WHERE id=$2`, legacyHash, fileID); err != nil {
			t.Fatalf("seed legacy hash: %v", err)
		}
	} else if _, err := source.Pool.Exec(ctx, `ALTER TABLE teldrive.files DROP COLUMN hash`); err != nil {
		t.Fatalf("prepare pre-hash legacy schema: %v", err)
	}

	// Give every table distinct known timestamps so preservation and fallback
	// can be checked independently of the migration's clock.
	if _, err := source.Pool.Exec(ctx, `
UPDATE teldrive.users SET created_at='2020-01-01T00:00:00Z', updated_at='2021-01-01T00:00:00Z';
UPDATE teldrive.channels SET created_at='2020-01-01T00:00:00Z';
UPDATE teldrive.files SET created_at='2020-01-01T00:00:00Z', updated_at='2021-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"users", "channels", "files"} {
		for _, column := range []string{"created_at", "updated_at"} {
			if table == "channels" && column == "updated_at" {
				continue
			}
			drop := timestamps == "neither" || (timestamps == "created_only" && column == "updated_at") || (timestamps == "updated_only" && column == "created_at")
			name := pgx.Identifier{"teldrive", table}.Sanitize()
			col := pgx.Identifier{column}.Sanitize()
			if drop {
				if _, err := source.Pool.Exec(ctx, "ALTER TABLE "+name+" DROP COLUMN "+col); err != nil {
					t.Fatal(err)
				}
			} else if timestamps == "null" {
				if _, err := source.Pool.Exec(ctx, "ALTER TABLE "+name+" ALTER COLUMN "+col+" DROP NOT NULL"); err != nil {
					t.Fatal(err)
				}
				if _, err := source.Pool.Exec(ctx, "UPDATE "+name+" SET "+col+"=NULL"); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	started := time.Now().Add(-time.Minute)
	verifier := verifierFunc(func(_ context.Context, token string) (bots.Identity, error) {
		if token == "301:b-valid" {
			return bots.Identity{ID: 301, Username: "storage_bot"}, nil
		}
		return bots.Identity{}, bots.ErrNotBot
	})
	if _, _, err := legacymigrate.MigrateIfNeeded(ctx, database.Config{URL: source.URL}, "", verifier); err == nil || !strings.Contains(err.Error(), "security.data-key") {
		t.Fatalf("empty data-key error = %v", err)
	}
	dryReport, err := legacymigrate.Run(ctx, legacymigrate.Config{
		SourceURL: source.URL, Target: database.Config{URL: source.URL},
		DataKey: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", EncryptionKeyVersion: 1,
	})
	if err != nil {
		t.Fatalf("dry-run legacy migration: %v", err)
	}
	report, migrated, err := legacymigrate.MigrateIfNeeded(
		ctx,
		database.Config{URL: source.URL},
		"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		verifier,
	)
	if err != nil {
		t.Fatalf("MigrateIfNeeded() error = %v", err)
	}
	if !migrated {
		t.Fatal("legacy database was not migrated")
	}
	for _, table := range []string{"users", "channels", "files"} {
		rows, err := source.Pool.Query(ctx, "SELECT created_at, updated_at FROM "+pgx.Identifier{"teldrive", table}.Sanitize())
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var created, updated time.Time
			if err := rows.Scan(&created, &updated); err != nil {
				t.Fatal(err)
			}
			if timestamps == "neither" || timestamps == "null" || (table == "channels" && timestamps == "updated_only") {
				if created.Before(started) || created.After(time.Now()) || !created.Equal(updated) {
					t.Fatalf("%s: invalid migration-time fallback: %v, %v", table, created, updated)
				}
				continue
			}
			wantCreated := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
			wantUpdated := time.Date(2021, 1, 1, 0, 0, 0, 0, time.UTC)
			if timestamps == "updated_only" {
				wantCreated = wantUpdated
			}
			if timestamps == "created_only" || table == "channels" {
				wantUpdated = wantCreated
			}
			if !created.Equal(wantCreated) || !updated.Equal(wantUpdated) {
				t.Fatalf("%s: timestamps = %v, %v; want %v, %v", table, created, updated, wantCreated, wantUpdated)
			}
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
	}
	if report.Users != 2 || report.Channels != 1 || report.Bots != 3 || report.Folders != 1 || report.Files != 2 || report.FileParts != 1 || report.SkippedZero != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if dryReport.Bots != report.Bots || dryReport.Files != report.Files || dryReport.FileParts != report.FileParts {
		t.Fatalf("dry-run report disagrees with migration: dry=%+v, applied=%+v", dryReport, report)
	}
	var hashAlgorithm, hashValue *string
	if err := source.Pool.QueryRow(ctx, `SELECT hash_algorithm, hash_value FROM teldrive.files WHERE id=$1`, fileID).Scan(&hashAlgorithm, &hashValue); err != nil {
		t.Fatalf("inspect migrated hash: %v", err)
	}
	if hasHash {
		if hashAlgorithm == nil || *hashAlgorithm != "blake3-tree" || hashValue == nil || *hashValue != legacyHash {
			t.Fatalf("existing legacy hash was not preserved: algorithm=%v, value=%v", hashAlgorithm, hashValue)
		}
	} else if hashAlgorithm != nil || hashValue != nil {
		t.Fatalf("missing legacy hash was fabricated: algorithm=%v, value=%v", hashAlgorithm, hashValue)
	}
	var unhashed bool
	if err := source.Pool.QueryRow(ctx, `SELECT hash_algorithm IS NULL AND hash_value IS NULL FROM teldrive.files WHERE id=$1`, rootFileID).Scan(&unhashed); err != nil || !unhashed {
		t.Fatalf("unhashed file gained a hash: unhashed=%v, err=%v", unhashed, err)
	}

	var users, channels, botCount, files, parts int
	if err := source.Pool.QueryRow(ctx, `SELECT
(SELECT count(*) FROM teldrive.users),
(SELECT count(*) FROM teldrive.channels),
(SELECT count(*) FROM teldrive.bots),
(SELECT count(*) FROM teldrive.files),
(SELECT count(*) FROM teldrive.file_parts)`).Scan(&users, &channels, &botCount, &files, &parts); err != nil {
		t.Fatalf("count target rows: %v", err)
	}
	if users != 2 || channels != 1 || botCount != 3 || files != 3 || parts != 1 {
		t.Fatalf("target counts = %d,%d,%d,%d,%d", users, channels, botCount, files, parts)
	}
	var tokenCiphertext []byte
	if err := source.Pool.QueryRow(ctx, `SELECT token_ciphertext FROM teldrive.bots WHERE user_id=101 AND bot_id=301`).Scan(&tokenCiphertext); err != nil {
		t.Fatalf("load migrated bot token: %v", err)
	}
	cipher, err := secureblob.New("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA")
	if err != nil {
		t.Fatalf("create data-key cipher: %v", err)
	}
	plainToken, err := cipher.Open("bot-token", tokenCiphertext)
	if err != nil {
		t.Fatalf("decrypt migrated bot token: %v", err)
	}
	if string(plainToken) != "301:b-valid" {
		t.Fatalf("migrated bot token = %q, want valid duplicate", plainToken)
	}
	for _, botID := range []int64{302, 303} {
		if err := source.Pool.QueryRow(ctx, `SELECT token_ciphertext FROM teldrive.bots WHERE user_id=101 AND bot_id=$1`, botID).Scan(&tokenCiphertext); err != nil {
			t.Fatalf("load recovered bot %d: %v", botID, err)
		}
		plainToken, err := cipher.Open("bot-token", tokenCiphertext)
		if err != nil {
			t.Fatalf("decrypt recovered bot %d: %v", botID, err)
		}
		recoveredID, err := bots.TokenBotID(string(plainToken))
		if err != nil || recoveredID != botID {
			t.Fatalf("recovered bot ID=%d, want %d, err=%v", recoveredID, botID, err)
		}
	}

	var ownerRole, userRole string
	if err := source.Pool.QueryRow(ctx, `SELECT
(SELECT role::text FROM teldrive.users WHERE user_id=101),
(SELECT role::text FROM teldrive.users WHERE user_id=102)`).Scan(&ownerRole, &userRole); err != nil {
		t.Fatalf("inspect migrated roles: %v", err)
	}
	if ownerRole != "owner" || userRole != "user" {
		t.Fatalf("migrated roles = %q, %q; want owner, user", ownerRole, userRole)
	}
	var rootParentMissing bool
	if err := source.Pool.QueryRow(ctx, `SELECT parent_id IS NULL FROM teldrive.files WHERE id=$1`, rootFileID).Scan(&rootParentMissing); err != nil {
		t.Fatalf("inspect top-level file: %v", err)
	}
	if !rootParentMissing {
		t.Fatal("synthetic root child was not promoted to the v2 root")
	}
	var folderParentMissing, nestedFileParentPreserved, syntheticRootMissing bool
	if err := source.Pool.QueryRow(ctx, `SELECT
(SELECT parent_id IS NULL FROM teldrive.files WHERE id=$1),
(SELECT parent_id = $1 FROM teldrive.files WHERE id=$2),
NOT EXISTS (SELECT 1 FROM teldrive.files WHERE id=$3)`, folderID, fileID, syntheticRootID).Scan(&folderParentMissing, &nestedFileParentPreserved, &syntheticRootMissing); err != nil {
		t.Fatalf("inspect migrated root hierarchy: %v", err)
	}
	if !folderParentMissing || !nestedFileParentPreserved || !syntheticRootMissing {
		t.Fatalf("migrated root hierarchy = folder parent missing %v, nested parent preserved %v, synthetic root missing %v", folderParentMissing, nestedFileParentPreserved, syntheticRootMissing)
	}
	var unresolved bool
	if err := source.Pool.QueryRow(ctx, `SELECT plain_size IS NULL AND stored_size IS NULL FROM teldrive.file_parts WHERE file_id=$1`, fileID).Scan(&unresolved); err != nil {
		t.Fatalf("inspect migrated part: %v", err)
	}
	if !unresolved {
		t.Fatal("legacy part sizes were unexpectedly populated")
	}
	var backupUserCount, backupBotCount int
	if err := source.Pool.QueryRow(ctx, `SELECT
(SELECT count(*) FROM `+pgx.Identifier{report.BackupSchema}.Sanitize()+`.users),
(SELECT count(*) FROM `+pgx.Identifier{report.BackupSchema}.Sanitize()+`.bots)`).Scan(&backupUserCount, &backupBotCount); err != nil {
		t.Fatalf("inspect backup schema: %v", err)
	}
	if backupUserCount != 2 || backupBotCount != 5 {
		t.Fatalf("backup counts = users %d, bots %d; want 2, 5", backupUserCount, backupBotCount)
	}
	var backupZeroIDs int
	if err := source.Pool.QueryRow(ctx, `SELECT count(*) FROM `+pgx.Identifier{report.BackupSchema}.Sanitize()+`.bots WHERE bot_id=0`).Scan(&backupZeroIDs); err != nil || backupZeroIDs != 3 {
		t.Fatalf("legacy zero-ID records were modified: count=%d, err=%v", backupZeroIDs, err)
	}
	var backupHasHash bool
	if err := source.Pool.QueryRow(ctx, `SELECT EXISTS (
SELECT 1 FROM pg_attribute
WHERE attrelid = to_regclass($1) AND attname = 'hash'
  AND attnum > 0 AND NOT attisdropped
)`, report.BackupSchema+".files").Scan(&backupHasHash); err != nil || backupHasHash != hasHash {
		t.Fatalf("legacy hash schema changed: has_hash=%v, want %v, err=%v", backupHasHash, hasHash, err)
	}
	var gooseMoved bool
	if err := source.Pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL AND to_regclass('public.goose_db_version') IS NULL`, report.BackupSchema+".goose_db_version").Scan(&gooseMoved); err != nil {
		t.Fatalf("inspect moved goose table: %v", err)
	}
	if !gooseMoved {
		t.Fatal("legacy goose table was not moved into the backup schema")
	}
	var eventCount, streamStateCount int
	if err := source.Pool.QueryRow(ctx, `SELECT
(SELECT count(*) FROM teldrive.user_events),
(SELECT count(*) FROM teldrive.user_event_stream_state)`).Scan(&eventCount, &streamStateCount); err != nil {
		t.Fatalf("inspect migrated event history: %v", err)
	}
	if eventCount != 0 || streamStateCount != 0 {
		t.Fatalf("migration-generated event history = events %d, stream states %d; want 0, 0", eventCount, streamStateCount)
	}

	service := catalog.NewService(source.Pool, nil)
	if _, err := service.Move(ctx, 101, rootFileID, &folderID, nil); err != nil {
		t.Fatalf("move file after schema cutover: %v", err)
	}
	if _, err := source.Pool.Exec(ctx, `UPDATE teldrive.channels SET health='healthy' WHERE user_id=101 AND channel_id=201`); err != nil {
		t.Fatalf("update channel after schema cutover: %v", err)
	}
	uploadID := uuid.New()
	if _, err := source.Pool.Exec(ctx, `
INSERT INTO teldrive.upload_sessions (
    id,user_id,parent_id,name,expected_size,mod_time,part_size,expires_at
) VALUES ($1,101,$2,'new.bin',1,now(),1,now()+interval '1 hour')`, uploadID, folderID); err != nil {
		t.Fatalf("create upload after schema cutover: %v", err)
	}
	if _, err := source.Pool.Exec(ctx, `
INSERT INTO teldrive.file_shares (file_id,owner_id,token_prefix,token_hash)
VALUES ($1,101,'prefix',decode('01020304','hex'))`, rootFileID); err != nil {
		t.Fatalf("create share after schema cutover: %v", err)
	}
	rows, err := source.Pool.Query(ctx, `SELECT event_type, count(*) FROM teldrive.user_events GROUP BY event_type`)
	if err != nil {
		t.Fatalf("inspect post-cutover events: %v", err)
	}
	events := make(map[string]int)
	for rows.Next() {
		var eventType string
		var count int
		if err := rows.Scan(&eventType, &count); err != nil {
			rows.Close()
			t.Fatalf("scan post-cutover event: %v", err)
		}
		events[eventType] = count
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate post-cutover events: %v", err)
	}
	wantEvents := map[string]int{
		"file.updated":    1,
		"channel.updated": 1,
		"upload.created":  1,
		"share.created":   1,
	}
	if len(events) != len(wantEvents) {
		t.Fatalf("post-cutover events = %#v, want %#v", events, wantEvents)
	}
	for eventType, want := range wantEvents {
		if events[eventType] != want {
			t.Fatalf("post-cutover event %q count = %d, want %d", eventType, events[eventType], want)
		}
	}
	var streamAtLatest bool
	if err := source.Pool.QueryRow(ctx, `SELECT
(SELECT last_event_id FROM teldrive.user_event_stream_state WHERE user_id=101) =
(SELECT max(id) FROM teldrive.user_events WHERE user_id=101)`).Scan(&streamAtLatest); err != nil {
		t.Fatalf("inspect post-cutover event stream state: %v", err)
	}
	if !streamAtLatest {
		t.Fatal("post-cutover event stream state did not advance to the latest event")
	}
	if _, migrated, err := legacymigrate.MigrateIfNeeded(ctx, database.Config{URL: source.URL}, "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", verifier); err != nil || migrated {
		t.Fatalf("second migration = migrated %v, error %v", migrated, err)
	}
}

type verifierFunc func(context.Context, string) (bots.Identity, error)

func (f verifierFunc) Verify(ctx context.Context, token string) (bots.Identity, error) {
	return f(ctx, token)
}
