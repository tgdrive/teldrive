//go:build integration

package jobs

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/bots"
	"github.com/tgdrive/teldrive/v2/internal/secureblob"
	testpostgres "github.com/tgdrive/teldrive/v2/internal/testutil/postgres"
)

type sweepBotVerifier struct{ calls map[int64]int }

func (v *sweepBotVerifier) Verify(_ context.Context, token string) (bots.Identity, error) {
	id, err := bots.TokenBotID(token)
	v.calls[id]++
	if id == 305 {
		return bots.Identity{}, tgerr.New(401, "USER_DEACTIVATED_BAN")
	}
	if id == 101 {
		return bots.Identity{}, errors.New("temporary network failure")
	}
	return bots.Identity{ID: id}, err
}

func TestBotHealthSweepPagesAcrossOwners(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	if _, err := db.Pool.Exec(ctx, "INSERT INTO users (user_id) VALUES (1001),(1002)"); err != nil {
		t.Fatal(err)
	}
	cipher, err := secureblob.NewWithKey(bytes.Repeat([]byte{2}, 32), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	verifier := &sweepBotVerifier{calls: map[int64]int{}}
	svc, err := bots.NewService(db.Pool, cipher, verifier)
	if err != nil {
		t.Fatal(err)
	}
	tokens := make([]string, 205)
	for i := range tokens {
		tokens[i] = fmt.Sprintf("%d:secret", 101+i)
	}
	if _, err := svc.InsertPending(ctx, 1001, tokens); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.InsertPending(ctx, 1002, []string{"777:secret", "778:disabled"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Pool.Exec(ctx, "UPDATE bots SET enabled=TRUE WHERE bot_id<>778"); err != nil {
		t.Fatal(err)
	}
	worker := NewBotHealthWorker(db.Pool, svc)
	if err := worker.Work(ctx, nil); err == nil {
		t.Fatal("inconclusive check not reported")
	}
	if len(verifier.calls) != 206 || verifier.calls[777] != 1 || verifier.calls[778] != 0 {
		t.Fatalf("checked %d bots; pagination or disabled filtering failed", len(verifier.calls))
	}
	for _, check := range []struct {
		user, bot int64
		enabled   bool
	}{
		{1001, 101, true}, {1001, 305, false}, {1002, 777, true}, {1002, 778, false},
	} {
		row, err := svc.Get(ctx, check.user, check.bot)
		if err != nil || row.Enabled != check.enabled {
			t.Fatalf("bot %d health state incorrect: %v", check.bot, err)
		}
	}
	// A sweep with no enabled bots is a successful no-op.
	if _, err := db.Pool.Exec(ctx, "UPDATE bots SET enabled=FALSE"); err != nil {
		t.Fatal(err)
	}
	if err := worker.Work(ctx, nil); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeSeedsBotHealthAndPreservesSchedule(t *testing.T) {
	db := testpostgres.New(t)
	ctx := context.Background()
	cipher, err := secureblob.NewWithKey(bytes.Repeat([]byte{2}, 32), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	svc, err := bots.NewService(db.Pool, cipher, &sweepBotVerifier{calls: map[int64]int{}})
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := NewRuntimeWithSchemaAndBotProvision(db.Pool, defaultsStorage{}, "teldrive", svc, nil, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Stop(context.Background()) })
	found := false
	for _, template := range runtime.PeriodicJobCatalog() {
		if template.Kind == BotHealthKind {
			found = true
		}
	}
	if !found {
		t.Fatal("bot health template missing")
	}
	rows, err := runtime.ListPeriodicJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found = false
	for _, row := range rows {
		if row.ID == botHealthPeriodicID {
			found = true
			if row.Schedule.CronExpression != "@every 12h" {
				t.Fatalf("schedule = %s", row.Schedule.CronExpression)
			}
		}
	}
	if !found {
		t.Fatal("bot health job not seeded")
	}
	if _, err := runtime.UpdatePeriodicJob(ctx, botHealthPeriodicID, PeriodicJobInput{
		ID: botHealthPeriodicID, Kind: BotHealthKind, Args: rawArgs(BotHealthArgs{}),
		Queue: CleanupQueue, Priority: 3, MaxAttempts: 1,
		Schedule: PeriodicSchedule{CronExpression: "@every 24h", CronTimezone: maintenanceTimezone},
	}); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if err := runtime.Start(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err = runtime.ListPeriodicJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.ID == botHealthPeriodicID && row.Schedule.CronExpression != "@every 24h" {
			t.Fatal("restart overwrote health schedule")
		}
	}
}
