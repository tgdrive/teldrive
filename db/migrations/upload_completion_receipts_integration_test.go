//go:build integration

package migrations_test

import (
	"context"
	"strings"
	"testing"

	"github.com/tgdrive/teldrive/v2/db/migrations"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

func TestCompletionReceiptMigrationPreservesPublishedFiles(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	// Recreate the pre-migration state, including a completed upload whose
	// published file was already purged (file_id is NULL).
	if _, err := db.Pool.Exec(ctx, `
DROP TABLE upload_completion_receipts;
INSERT INTO users(user_id) VALUES (1001);
INSERT INTO channels(channel_id,user_id,name,selected) VALUES (9001,1001,'storage',true);
INSERT INTO files(id,user_id,name,kind,size,encryption,status,mod_time)
VALUES ('00000000-0000-0000-0000-000000000001',1001,'published','file',4,false,'active',now());
INSERT INTO file_parts(file_id,part_no,channel_id,message_id,plain_size,stored_size)
VALUES ('00000000-0000-0000-0000-000000000001',1,9001,101,4,4);
INSERT INTO upload_sessions(id,user_id,name,expected_size,mod_time,part_size,state,file_id,completed_at,expires_at)
VALUES
 ('00000000-0000-0000-0000-000000000002',1001,'published',4,now(),4,'completed',
  '00000000-0000-0000-0000-000000000001',now(),now()+interval '1 day'),
 ('00000000-0000-0000-0000-000000000003',1001,'purged',4,now(),4,'completed',NULL,now(),now()+interval '1 day'),
 ('00000000-0000-0000-0000-000000000004',1001,'active',4,now(),4,'open',NULL,NULL,now()+interval '1 day');
INSERT INTO upload_parts(upload_id,part_no,channel_id,message_id,plain_size,stored_size,state)
VALUES
 ('00000000-0000-0000-0000-000000000002',1,9001,101,4,4,'stored'),
 ('00000000-0000-0000-0000-000000000004',1,9001,102,4,4,'stored');
`); err != nil {
		t.Fatal(err)
	}
	migration, err := migrations.Files.ReadFile("000016_upload_completion_receipts.sql")
	if err != nil {
		t.Fatal(err)
	}
	up := strings.Split(strings.Split(string(migration), "-- +goose Up")[1], "-- +goose Down")[0]
	if _, err := db.Pool.Exec(ctx, strings.ReplaceAll(up, "/* TEMPLATE: schema */", "")); err != nil {
		t.Fatal(err)
	}
	var receipts, completed, sessions, parts, files, publishedParts int
	if err := db.Pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM upload_completion_receipts),
 (SELECT count(*) FROM upload_sessions WHERE state='completed'),
 (SELECT count(*) FROM upload_sessions),
 (SELECT count(*) FROM upload_parts),
 (SELECT count(*) FROM files),
 (SELECT count(*) FROM file_parts)`).
		Scan(&receipts, &completed, &sessions, &parts, &files, &publishedParts); err != nil {
		t.Fatal(err)
	}
	if receipts != 1 || completed != 0 || sessions != 1 || parts != 1 || files != 1 || publishedParts != 1 {
		t.Fatalf("receipts=%d completed=%d sessions=%d parts=%d files=%d file parts=%d",
			receipts, completed, sessions, parts, files, publishedParts)
	}
}
