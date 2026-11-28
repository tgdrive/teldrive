//go:build integration

package uploads_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
	"github.com/tgdrive/teldrive/v2/internal/uploads"
)

func TestCompletionReceiptReplacesTransferHistory(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUploadOwner(t, db.Pool, 1001, 9001)
	parentID := uuid.New()
	if _, err := db.Pool.Exec(ctx, `INSERT INTO files(id,user_id,name,kind,size,encryption,status,mod_time)
VALUES ($1,1001,'destination','folder',0,false,'active',now())`, parentID); err != nil {
		t.Fatal(err)
	}
	svc := uploads.NewService(db.Pool)
	session, err := svc.Create(ctx, uploads.CreateInput{
		UserID: 1001, ParentID: &parentID, Name: "receipt.bin", ExpectedSize: 4, PartSize: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	uploadID := mustUploadUUID(t, session.ID)
	claimAndStore(t, ctx, svc, uploadID, 1, []byte("data"), 101)

	// Simultaneous completion requests must publish once even when the losing
	// request's SELECT FOR UPDATE observes that the session has been deleted.
	type result struct {
		file *sqlcgen.File
		err  error
	}
	start := make(chan struct{})
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			file, err := svc.Complete(ctx, 1001, uploadID)
			results <- result{file, err}
		}()
	}
	close(start)
	first, second := <-results, <-results
	if first.err != nil || second.err != nil {
		t.Fatalf("concurrent completion: %v, %v", first.err, second.err)
	}
	if first.file.ID != second.file.ID {
		t.Fatal("completion published two files")
	}
	fileID := mustUploadUUID(t, first.file.ID)
	var sessions, parts, receipts, publishedParts int
	if err := db.Pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM upload_sessions WHERE id=$1),
 (SELECT count(*) FROM upload_parts WHERE upload_id=$1),
 (SELECT count(*) FROM upload_completion_receipts WHERE upload_id=$1),
 (SELECT count(*) FROM file_parts WHERE file_id=$2)`, uploadID, fileID).
		Scan(&sessions, &parts, &receipts, &publishedParts); err != nil {
		t.Fatal(err)
	}
	if sessions != 0 || parts != 0 || receipts != 1 || publishedParts != 1 {
		t.Fatalf("sessions=%d parts=%d receipts=%d published parts=%d", sessions, parts, receipts, publishedParts)
	}
	part, err := svc.GetPart(ctx, 1001, uploadID, 1)
	if err != nil || part.MessageID.Int64 != 101 || part.State != sqlcgen.UploadPartStateStored {
		t.Fatalf("completed part retry: %+v, %v", part, err)
	}
	for _, lookup := range []func() error{
		func() error { _, err := svc.Get(ctx, 2002, uploadID); return err },
		func() error { _, err := svc.Complete(ctx, 2002, uploadID); return err },
		func() error { _, err := svc.GetPart(ctx, 2002, uploadID, 1); return err },
	} {
		if err := lookup(); !errors.Is(err, uploads.ErrNotFound) {
			t.Fatalf("cross-user receipt lookup: %v", err)
		}
	}
	// Shared-folder retries must authorize the original destination, not a
	// new location chosen by moving the published file.
	if _, err := db.Pool.Exec(ctx, `UPDATE files SET parent_id=NULL WHERE id=$1`, fileID); err != nil {
		t.Fatal(err)
	}
	completed, err := svc.GetAnyOwner(ctx, uploadID)
	if err != nil || mustUploadUUID(t, completed.ParentID) != parentID || completed.State != sqlcgen.UploadStateCompleted {
		t.Fatalf("original completion destination: %+v, %v", completed, err)
	}
	if _, err := db.Pool.Exec(ctx, `DELETE FROM files WHERE id=$1`, fileID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Complete(ctx, 1001, uploadID); !errors.Is(err, uploads.ErrNotFound) {
		t.Fatalf("receipt after file deletion: %v", err)
	}
}

func TestCompletionReceiptFailureRollsBackPublication(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	seedUploadOwner(t, db.Pool, 1001, 9001)
	svc := uploads.NewService(db.Pool)
	session, err := svc.Create(ctx, uploads.CreateInput{
		UserID: 1001, Name: "atomic.bin", ExpectedSize: 4, PartSize: 4,
	})
	if err != nil {
		t.Fatal(err)
	}
	uploadID := mustUploadUUID(t, session.ID)
	claimAndStore(t, ctx, svc, uploadID, 1, []byte("data"), 101)
	if _, err := db.Pool.Exec(ctx, `
CREATE FUNCTION reject_completion_receipt() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN RAISE EXCEPTION 'receipt persistence failed'; END $$;
CREATE TRIGGER reject_receipt BEFORE INSERT ON upload_completion_receipts
FOR EACH ROW EXECUTE FUNCTION reject_completion_receipt();`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Complete(ctx, 1001, uploadID); err == nil {
		t.Fatal("expected receipt insertion failure")
	}
	var files, parts, receipts int
	if err := db.Pool.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM files),
 (SELECT count(*) FROM upload_parts WHERE upload_id=$1),
 (SELECT count(*) FROM upload_completion_receipts)`, uploadID).Scan(&files, &parts, &receipts); err != nil {
		t.Fatal(err)
	}
	retained, err := svc.Get(ctx, 1001, uploadID)
	if err != nil || retained.State != sqlcgen.UploadStateOpen || files != 0 || parts != 1 || receipts != 0 {
		t.Fatalf("rollback: session=%+v err=%v files=%d parts=%d receipts=%d", retained, err, files, parts, receipts)
	}
}
