//go:build integration

package fileops

import (
	"context"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/tgdrive/teldrive/v2/internal/catalog"
	"github.com/tgdrive/teldrive/v2/internal/channels"
	"github.com/tgdrive/teldrive/v2/internal/dbtypes"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

func TestCopyFolderLeavesTrashBehind(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, "INSERT INTO users (user_id) VALUES (1001)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, "INSERT INTO channels (channel_id,user_id,name,selected) VALUES (9001,1001,'storage',true)"); err != nil {
		t.Fatal(err)
	}
	sourceID := insertFolder(t, db, nil, "source")
	folderID := insertFolder(t, db, &sourceID, "folder")
	trashedID := insertFolder(t, db, &sourceID, "trashed")
	insertFolder(t, db, &trashedID, "active below trash")
	if _, err := db.Pool.Exec(ctx, `
UPDATE files SET status='trashed', deleted_at=now() WHERE id=$1`, trashedID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, `
WITH inserted AS (
  INSERT INTO files (user_id,parent_id,name,kind,size,encryption,status,mod_time,deleted_at)
  VALUES (1001,$1,'keep.txt','file',1,false,'active',now(),NULL),
         (1001,$1,'keep.txt','file',1,false,'trashed',now(),now()),
         (1001,$1,'purging.txt','file',1,false,'deletion_pending',now(),now()),
         (1001,$2,'nested.txt','file',1,false,'active',now(),NULL)
  RETURNING id
)
INSERT INTO file_parts (file_id,part_no,channel_id,message_id,plain_size,stored_size,checksum,block_hashes)
SELECT id, 1, 9001, row_number() OVER ()::bigint, 1, 1, repeat('a',64), decode(repeat('ab',32),'hex')
FROM inserted`, sourceID, folderID); err != nil {
		t.Fatal(err)
	}
	storage := &fileStorage{messages: map[int64][]byte{1: {'x'}, 2: {'x'}, 3: {'x'}, 4: {'x'}}, nextID: 4}
	service, err := NewService(db.Pool, catalog.NewService(db.Pool, nil), channels.NewService(db.Pool, nil, channels.Config{PartLimit: 100}), storage)
	if err != nil {
		t.Fatal(err)
	}

	name := "copy"
	copied, err := service.Copy(ctx, CopyInput{UserID: 1001, FileID: sourceID, Name: &name})
	if err != nil {
		t.Fatalf("Copy() error = %v", err)
	}
	copiedID, _ := dbtypes.GoogleUUID(copied.ID)
	if got, want := subtreeNames(t, db, copiedID), []string{"copy", "folder", "keep.txt", "nested.txt"}; !slices.Equal(got, want) {
		t.Fatalf("copied entries = %q, want %q", got, want)
	}
}

func subtreeNames(t testing.TB, db *testpostgres.Database, rootID uuid.UUID) []string {
	t.Helper()
	var names []string
	if err := db.Pool.QueryRow(context.Background(), `
WITH RECURSIVE tree AS (
  SELECT id, name FROM files WHERE id=$1
  UNION ALL
  SELECT child.id, child.name FROM files child JOIN tree ON child.parent_id=tree.id
)
SELECT array_agg(name::text ORDER BY name::text) FROM tree`, rootID).Scan(&names); err != nil {
		t.Fatal(err)
	}
	return names
}
