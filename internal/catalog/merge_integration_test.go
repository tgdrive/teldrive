//go:build integration

package catalog_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/tgdrive/teldrive/v2/internal/catalog"
	"github.com/tgdrive/teldrive/v2/internal/dbtypes"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

func TestMoveMergesFolders(t *testing.T) {
	for _, policy := range []string{"replace", "skip"} {
		for _, bulk := range []bool{false, true} {
			name := "single"
			if bulk {
				name = "bulk"
			}
			t.Run(policy+"/"+name, func(t *testing.T) {
				db := testpostgres.New(t)
				ctx := context.Background()
				seedUser(t, db.Pool, 1001)
				add := func(parent *uuid.UUID, name, kind string) uuid.UUID {
					t.Helper()
					id := uuid.New()
					var size *int64
					if kind == "file" {
						zero := int64(0)
						size = &zero
					}
					_, err := db.Pool.Exec(ctx, `INSERT INTO files
					(id,user_id,parent_id,name,kind,status,mod_time,size)
					VALUES ($1,1001,$2,$3,$4,'active',now(),$5)`, id, parent, name, kind, size)
					if err != nil {
						t.Fatal(err)
					}
					return id
				}
				from := add(nil, "from", "folder")
				to := add(nil, "to", "folder")
				source := add(&from, "same", "folder")
				destination := add(&to, "same", "folder")
				sourceNested := add(&source, "nested", "folder")
				destNested := add(&destination, "nested", "folder")
				moved := add(&sourceNested, "new.txt", "file")
				preserved := add(&destNested, "existing.txt", "file")
				incoming := add(&sourceNested, "duplicate.txt", "file")
				replaced := add(&destNested, "duplicate.txt", "file")
				empty := add(&source, "empty", "folder")
				svc := catalog.NewService(db.Pool, nil)
				if bulk {
					items, err := svc.BulkMove(ctx, 1001, []uuid.UUID{source}, &to, policy)
					if err != nil || len(items) != 1 || items[0].ID != dbtypes.UUID(destination) {
						t.Fatalf("BulkMove() = %#v, %v", items, err)
					}
				} else {
					item, err := svc.MoveWithPolicy(ctx, 1001, source, &to, nil, policy)
					if err != nil || item.ID != dbtypes.UUID(destination) {
						t.Fatalf("MoveWithPolicy() = %#v, %v", item, err)
					}
				}
				for _, check := range []struct {
					id     uuid.UUID
					parent uuid.UUID
					status string
				}{
					{destination, to, "active"},
					{destNested, destination, "active"},
					{moved, destNested, "active"},
					{preserved, destNested, "active"},
					{incoming, destNested, "active"},
					{empty, destination, "active"},
					{replaced, destNested, "trashed"},
					{sourceNested, source, "trashed"},
					{source, from, "trashed"},
				} {
					if policy == "skip" {
						switch check.id {
						case incoming:
							check.parent = sourceNested
						case replaced, sourceNested, source:
							check.status = "active"
						}
					}
					var parent uuid.UUID
					var status string
					if err := db.Pool.QueryRow(ctx, "SELECT parent_id,status FROM files WHERE id=$1", check.id).Scan(&parent, &status); err != nil {
						t.Fatal(err)
					}
					if parent != check.parent || status != check.status {
						t.Errorf("%s: parent/status = %s/%s; want %s/%s", check.id, parent, status, check.parent, check.status)
					}
				}
			})
		}
	}
}

func TestMergeMoveRollsBackOnTypeConflict(t *testing.T) {
	for _, sourceKind := range []string{"file", "folder"} {
		t.Run(sourceKind, func(t *testing.T) {
			db := testpostgres.New(t)
			ctx := context.Background()
			seedUser(t, db.Pool, 1001)
			from, to, first, source, destination := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
			destKind := "folder"
			if sourceKind == "folder" {
				destKind = "file"
			}
			_, err := db.Pool.Exec(ctx, `INSERT INTO files
				(id,user_id,parent_id,name,kind,status,mod_time,size) VALUES
				($1,1001,NULL,'from','folder','active',now(),NULL),
				($2,1001,NULL,'to','folder','active',now(),NULL),
				($3,1001,$1,'first','file','active',now(),0),
				($4,1001,$1,'same',$6::file_kind,'active',now(),CASE WHEN $6::file_kind='file' THEN 0 END),
				($5,1001,$2,'same',$7::file_kind,'active',now(),CASE WHEN $7::file_kind='file' THEN 0 END)`,
				from, to, first, source, destination, sourceKind, destKind)
			if err != nil {
				t.Fatal(err)
			}
			svc := catalog.NewService(db.Pool, nil)
			if _, err := svc.BulkMove(ctx, 1001, []uuid.UUID{first, source}, &to, "replace"); !errors.Is(err, catalog.ErrConflict) {
				t.Fatalf("type conflict = %v", err)
			}
			var parent uuid.UUID
			if err := db.Pool.QueryRow(ctx, "SELECT parent_id FROM files WHERE id=$1", first).Scan(&parent); err != nil {
				t.Fatal(err)
			}
			if parent != from {
				t.Fatal("earlier move was not rolled back")
			}
			var active int
			if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM files WHERE status='active'").Scan(&active); err != nil {
				t.Fatal(err)
			}
			if active != 5 {
				t.Fatalf("conflict changed active entries: %d", active)
			}
		})
	}
}

func TestMergeMoveSafetyChecks(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUser(t, db.Pool, 1001)
	seedUser(t, db.Pool, 1002)
	svc := catalog.NewService(db.Pool, nil)
	folder := func(userID int64, parent *uuid.UUID, name string) uuid.UUID {
		t.Helper()
		file, err := svc.CreateFolder(ctx, catalog.CreateFolderInput{UserID: userID, ParentID: parent, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		return mustUUID(t, file.ID)
	}
	from := folder(1001, nil, "from")
	to := folder(1001, nil, "to")
	source := folder(1001, &from, "same")
	destination := folder(1001, &to, "same")
	child := folder(1001, &source, "child")
	foreign := folder(1002, nil, "foreign")
	ancestor := folder(1001, nil, "ancestor")
	intermediate := folder(1001, &ancestor, "middle")
	nestedSame := folder(1001, &intermediate, "ancestor")
	stale := int64(-1)
	if _, err := svc.MoveWithPolicy(ctx, 1001, source, &to, &stale, "replace"); !errors.Is(err, catalog.ErrPrecondition) {
		t.Fatalf("stale generation = %v", err)
	}
	if _, err := svc.MoveWithPolicy(ctx, 1001, source, &child, nil, "replace"); !errors.Is(err, catalog.ErrCycle) {
		t.Fatalf("move into descendant = %v", err)
	}
	if _, err := svc.MoveWithPolicy(ctx, 1001, nestedSame, nil, nil, "replace"); !errors.Is(err, catalog.ErrCycle) {
		t.Fatalf("merge into ancestor = %v", err)
	}
	if _, err := svc.MoveWithPolicy(ctx, 1001, source, &foreign, nil, "replace"); !errors.Is(err, catalog.ErrInvalidParent) {
		t.Fatalf("foreign destination = %v", err)
	}
	if _, err := svc.MoveWithPolicy(ctx, 1002, source, &foreign, nil, "replace"); !errors.Is(err, catalog.ErrNotFound) {
		t.Fatalf("foreign source = %v", err)
	}
	if _, err := svc.BulkMove(ctx, 1001, []uuid.UUID{source, child}, &to, "replace"); !errors.Is(err, catalog.ErrConflict) {
		t.Fatalf("overlapping sources = %v", err)
	}
	item, err := svc.MoveWithPolicy(ctx, 1001, destination, &to, nil, "replace")
	if err != nil || item.ID != dbtypes.UUID(destination) {
		t.Fatalf("same-parent move = %#v, %v", item, err)
	}
	var active int
	if err := db.Pool.QueryRow(ctx, "SELECT count(*) FROM files WHERE status='active'").Scan(&active); err != nil {
		t.Fatal(err)
	}
	if active != 9 {
		t.Fatalf("safety checks changed entries: %d", active)
	}
}
