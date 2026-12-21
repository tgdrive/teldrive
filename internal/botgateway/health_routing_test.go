package botgateway

import (
	"errors"
	"testing"
	"time"

	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
)

func TestBotLoadAvoidsFloodWaitCooldownAndRecovers(t *testing.T) {
	t.Parallel()
	var load botLoad
	bots := []*sqlcgen.Bot{
		{BotID: 1},
		{BotID: 2},
	}

	// Put bot 1 into FLOOD_WAIT cooldown.
	load.reportResult(1, 50*time.Millisecond, tgerr.New(420, "FLOOD_WAIT_10"))

	// Even when start index points at bot 1, acquire must choose healthy bot 2.
	chosen := load.acquire(bots, 0, 2)
	if chosen.BotID != 2 {
		t.Fatalf("acquired bot = %d, want 2 while bot 1 is in FLOOD_WAIT cooldown", chosen.BotID)
	}
	load.release(chosen.BotID, 2)

	// If both bots are in cooldown, acquire still returns the least-loaded bot rather than failing.
	load.reportResult(2, 50*time.Millisecond, errors.New("transient timeout"))
	fallback := load.acquire(bots, 0, 1)
	if fallback == nil {
		t.Fatal("expected fallback bot when all bots are in cooldown")
	}
	load.release(fallback.BotID, 1)

	// Expire bot 1's cooldown manually and verify it becomes eligible again.
	load.mu.Lock()
	load.cooldownUntil[1] = time.Now().Add(-time.Second)
	load.mu.Unlock()

	recovered := load.acquire(bots, 0, 1)
	if recovered.BotID != 1 {
		t.Fatalf("recovered bot = %d, want 1 after cooldown expired", recovered.BotID)
	}
	load.release(recovered.BotID, 1)
}

func TestBotLoadPrefersLowerEWMALatencyOnTie(t *testing.T) {
	t.Parallel()
	var load botLoad
	bots := []*sqlcgen.Bot{
		{BotID: 1},
		{BotID: 2},
	}

	// Bot 1 is slow (250ms), bot 2 is fast (40ms).
	load.reportResult(1, 250*time.Millisecond, nil)
	load.reportResult(2, 40*time.Millisecond, nil)

	// Even starting rotation at bot 1, tie on active connections (0 == 0) picks faster bot 2.
	chosen := load.acquire(bots, 0, 2)
	if chosen.BotID != 2 {
		t.Fatalf("acquired bot = %d, want 2 (lower EWMA latency)", chosen.BotID)
	}
	// While bot 2 has active connections (2 > 0), next acquire still balances to idle bot 1.
	next := load.acquire(bots, 0, 2)
	if next.BotID != 1 {
		t.Fatalf("second acquired bot = %d, want 1 (lower active connections)", next.BotID)
	}
	load.release(chosen.BotID, 2)
	load.release(next.BotID, 2)
}

func TestBotLoadPreservesRoundRobinWhenLatenciesAreClose(t *testing.T) {
	t.Parallel()
	var load botLoad
	bots := []*sqlcgen.Bot{
		{BotID: 1},
		{BotID: 2},
	}

	// Both bots within 25ms threshold (50ms vs 60ms) -> rotation order wins.
	load.reportResult(1, 60*time.Millisecond, nil)
	load.reportResult(2, 50*time.Millisecond, nil)

	first := load.acquire(bots, 0, 1)
	load.release(first.BotID, 1)
	second := load.acquire(bots, 1, 1)
	load.release(second.BotID, 1)

	if first.BotID != 1 || second.BotID != 2 {
		t.Fatalf("round-robin order = (%d, %d), want (1, 2)", first.BotID, second.BotID)
	}
}

func TestBotLoadUploadErrorCooldownDoesNotPolluteEWMALatency(t *testing.T) {
	t.Parallel()
	var load botLoad
	bots := []*sqlcgen.Bot{
		{BotID: 1},
		{BotID: 2},
	}

	// Simulate an upload FLOOD_WAIT reported with zero latency.
	load.reportResult(1, 0, tgerr.New(420, "FLOOD_WAIT_15"))

	chosen := load.acquire(bots, 0, 8)
	if chosen.BotID != 2 {
		t.Fatalf("acquired bot = %d, want 2 while bot 1 is in upload FLOOD_WAIT cooldown", chosen.BotID)
	}
	load.release(chosen.BotID, 8)

	load.mu.Lock()
	_, hasEWMA := load.ewmaLatency[1]
	load.mu.Unlock()
	if hasEWMA {
		t.Fatal("expected zero-latency upload error report not to pollute ewmaLatency")
	}
}
