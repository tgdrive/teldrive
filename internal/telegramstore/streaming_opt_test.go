package telegramstore

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/cache"
)

func TestMigratingPoolDirectDCRoutingSkipsHomeDC(t *testing.T) {
	ctx := WithClientID(context.Background(), 99)
	var homeCalls, dc4Calls, charged atomic.Int32
	home := &testDCPool{InvokeFunc: func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		homeCalls.Add(1)
		req := input.(*tg.UploadGetFileRequest)
		if req.Location.(*tg.InputDocumentFileLocation).ID == 1 {
			output.(*tg.UploadFileBox).File = &tg.UploadFile{Bytes: []byte{1}}
			return nil
		}
		return tgerr.New(303, "FILE_MIGRATE_4")
	}}
	router := newMigratingPool(home, func(_ context.Context, dc int) (telegram.CloseInvoker, error) {
		if dc != 4 {
			return nil, fmt.Errorf("unexpected target DC %d", dc)
		}
		return &testDCPool{InvokeFunc: func(_ context.Context, _ bin.Encoder, output bin.Decoder) error {
			dc4Calls.Add(1)
			output.(*tg.UploadFileBox).File = &tg.UploadFile{Bytes: []byte{4}}
			return nil
		}}, nil
	}, func(api tg.Invoker) tg.Invoker {
		return telegram.InvokeFunc(func(callCtx context.Context, input bin.Encoder, output bin.Decoder) error {
			charged.Add(1)
			return api.Invoke(callCtx, input, output)
		})
	})
	defer router.Close()

	// First call with DC 1 teaches migratingPool that homeDC == 1.
	var out tg.UploadFileBox
	if err := router.Invoke(WithTargetDC(ctx, 1), &tg.UploadGetFileRequest{Location: &tg.InputDocumentFileLocation{ID: 1}}, &out); err != nil {
		t.Fatalf("home DC invoke: %v", err)
	}
	if homeCalls.Load() != 1 {
		t.Fatalf("homeCalls = %d, want 1", homeCalls.Load())
	}

	// Subsequent calls with WithTargetDC(4) must bypass home DC completely,
	// saving both a round trip and a rate-limit token per chunk.
	for i := range 4 {
		var dc4Out tg.UploadFileBox
		if err := router.Invoke(WithTargetDC(ctx, 4), &tg.UploadGetFileRequest{Location: &tg.InputDocumentFileLocation{ID: 4}}, &dc4Out); err != nil {
			t.Fatalf("direct DC 4 invoke %d: %v", i, err)
		}
		if got := dc4Out.File.(*tg.UploadFile).Bytes[0]; got != 4 {
			t.Fatalf("bytes = %d, want 4", got)
		}
	}
	if homeCalls.Load() != 1 {
		t.Fatalf("homeCalls after direct DC 4 calls = %d, want 1", homeCalls.Load())
	}
	if dc4Calls.Load() != 4 {
		t.Fatalf("dc4Calls = %d, want 4", dc4Calls.Load())
	}
	if charged.Load() != 5 {
		t.Fatalf("middleware charges = %d, want 5 (1 home + 4 direct DC 4)", charged.Load())
	}
}

func TestMigratingPoolDirectDCRoutingHandlesStaleHintRedirect(t *testing.T) {
	ctx := WithClientID(context.Background(), 100)
	var homeCalls, dc2Calls, dc4Calls atomic.Int32
	home := &testDCPool{InvokeFunc: func(_ context.Context, _ bin.Encoder, output bin.Decoder) error {
		homeCalls.Add(1)
		output.(*tg.UploadFileBox).File = &tg.UploadFile{Bytes: []byte{1}}
		return nil
	}}
	router := newMigratingPool(home, func(_ context.Context, dc int) (telegram.CloseInvoker, error) {
		switch dc {
		case 2:
			return &testDCPool{InvokeFunc: func(_ context.Context, _ bin.Encoder, _ bin.Decoder) error {
				dc2Calls.Add(1)
				return tgerr.New(303, "FILE_MIGRATE_4")
			}}, nil
		case 4:
			return &testDCPool{InvokeFunc: func(_ context.Context, _ bin.Encoder, output bin.Decoder) error {
				dc4Calls.Add(1)
				output.(*tg.UploadFileBox).File = &tg.UploadFile{Bytes: []byte{4}}
				return nil
			}}, nil
		default:
			return nil, fmt.Errorf("unexpected dc %d", dc)
		}
	}, unwrappedPool)
	defer router.Close()

	// Learn homeDC = 1 first.
	var homeOut tg.UploadFileBox
	if err := router.Invoke(WithTargetDC(ctx, 1), &tg.UploadGetFileRequest{Location: &tg.InputDocumentFileLocation{ID: 1}}, &homeOut); err != nil {
		t.Fatalf("learn homeDC: %v", err)
	}

	// Provide stale hint DC 2, which redirects to DC 4.
	var out tg.UploadFileBox
	if err := router.Invoke(WithTargetDC(ctx, 2), &tg.UploadGetFileRequest{Location: &tg.InputDocumentFileLocation{ID: 4}}, &out); err != nil {
		t.Fatalf("stale hint redirect: %v", err)
	}
	if got := out.File.(*tg.UploadFile).Bytes[0]; got != 4 {
		t.Fatalf("bytes = %d, want 4", got)
	}
	if homeCalls.Load() != 1 || dc2Calls.Load() != 1 || dc4Calls.Load() != 1 {
		t.Fatalf("calls home=%d dc2=%d dc4=%d, want 1/1/1", homeCalls.Load(), dc2Calls.Load(), dc4Calls.Load())
	}
}

type stripedBotLeaser struct {
	accounts []int64
	invokers map[int64]tg.Invoker

	mu      sync.Mutex
	next    int
	active  map[int64]int
	reports map[int64][]error
}

func (l *stripedBotLeaser) LeaseAccount(_ context.Context, _ int64, operation Operation, connections int) (AccountLease, error) {
	if operation != OperationDownload {
		return nil, ErrInvalidRequest
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	account := l.accounts[l.next%len(l.accounts)]
	l.next++
	l.active[account] += connections
	return &stripedBotLease{leaser: l, account: account, connections: connections}, nil
}

func (l *stripedBotLeaser) ReportAccountResult(accountID int64, _ time.Duration, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.reports == nil {
		l.reports = make(map[int64][]error)
	}
	l.reports[accountID] = append(l.reports[accountID], err)
}

func (l *stripedBotLeaser) activeLoad(account int64) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.active[account]
}

type stripedBotLease struct {
	leaser      *stripedBotLeaser
	account     int64
	connections int
	release     sync.Once
}

func (l *stripedBotLease) AccountID() int64 { return l.account }

func (l *stripedBotLease) RunPooled(ctx context.Context, _ int, fn func(context.Context, *tg.Client) error) error {
	invoker := l.leaser.invokers[l.account]
	return fn(WithClientID(ctx, l.account), tg.NewClient(invoker))
}

func (l *stripedBotLease) Release() {
	l.release.Do(func() {
		l.leaser.mu.Lock()
		l.leaser.active[l.account] -= l.connections
		l.leaser.mu.Unlock()
	})
}

func TestDownloadClientPoolMultiBotStripingAndFailover(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 4 full 1 MiB chunks + 16 KiB tail = 5 chunks total.
	data := make([]byte, 4*telegramReadChunk+16*1024)
	for i := range data {
		data[i] = byte((i*31 + 7) % 251)
	}

	var bot1Chunks, bot2Chunks atomic.Int32
	var bot1FloodInjected atomic.Bool
	makeBotInvoker := func(botID int64, counter *atomic.Int32, injectFloodOnOffset int64) tg.Invoker {
		return telegram.InvokeFunc(func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
			switch req := input.(type) {
			case *tg.ChannelsGetChannelsRequest:
				output.(*tg.MessagesChatsBox).Chats = &tg.MessagesChats{
					Chats: []tg.ChatClass{&tg.Channel{ID: 55, AccessHash: botID * 10, Broadcast: true}},
				}
				return nil
			case *tg.ChannelsGetMessagesRequest:
				output.(*tg.MessagesMessagesBox).Messages = &tg.MessagesChannelMessages{
					Messages: []tg.MessageClass{&tg.Message{
						ID: 77,
						Media: &tg.MessageMediaDocument{
							Document: &tg.Document{
								ID:            7700,
								AccessHash:    botID * 100,
								FileReference: []byte{byte(botID)},
								Size:          int64(len(data)),
								DCID:          4,
							},
						},
					}},
				}
				return nil
			case *tg.UploadGetFileRequest:
				// Verify each bot uses its own AccessHash, never another bot's.
				loc := req.Location.(*tg.InputDocumentFileLocation)
				if loc.AccessHash != botID*100 {
					return fmt.Errorf("bot %d received wrong access hash %d", botID, loc.AccessHash)
				}
				if injectFloodOnOffset >= 0 && req.Offset == injectFloodOnOffset && bot1FloodInjected.CompareAndSwap(false, true) {
					return tgerr.New(420, "FLOOD_WAIT_15")
				}
				counter.Add(1)
				end := min(req.Offset+int64(req.Limit), int64(len(data)))
				output.(*tg.UploadFileBox).File = &tg.UploadFile{Bytes: data[req.Offset:end]}
				return nil
			default:
				return fmt.Errorf("unexpected RPC %T", input)
			}
		})
	}

	leaser := &stripedBotLeaser{
		accounts: []int64{10, 20},
		active:   make(map[int64]int),
		invokers: map[int64]tg.Invoker{
			10: makeBotInvoker(10, &bot1Chunks, 2*telegramReadChunk),
			20: makeBotInvoker(20, &bot2Chunks, -1),
		},
	}

	c := cache.NewMemoryCache(1024)
	pool := newTestDownloadClientPool(t, leaser, DownloadClientPoolConfig{
		ReadBuffers:      8,
		ReadParallel:     4,
		MaxBotsPerStream: 2,
	})
	pool.globalCache = c

	session, err := pool.OpenDownloadSession(ctx, 7)
	if err != nil {
		t.Fatalf("OpenDownloadSession: %v", err)
	}
	if leaser.activeLoad(10) == 0 || leaser.activeLoad(20) == 0 {
		t.Fatalf("expected both bots leased, active loads: bot10=%d bot20=%d", leaser.activeLoad(10), leaser.activeLoad(20))
	}

	rc, err := session.OpenRange(ctx, RangeRequest{UserID: 7, ChannelID: 55, MessageID: 77, Offset: 0, Length: -1})
	if err != nil {
		t.Fatalf("OpenRange: %v", err)
	}
	got, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("downloaded bytes mismatch: got %d bytes, want %d", len(got), len(data))
	}

	// Both bots should have served chunks, and chunk 2 (offset 2 MiB) should have
	// failed over from bot 10 (FLOOD_WAIT_15) to bot 20.
	if bot1Chunks.Load() == 0 || bot2Chunks.Load() == 0 {
		t.Fatalf("expected striping across both bots, got bot10=%d bot20=%d", bot1Chunks.Load(), bot2Chunks.Load())
	}
	if !bot1FloodInjected.Load() {
		t.Fatal("expected FLOOD_WAIT failover to be exercised on bot 10")
	}

	// Verify health telemetry was reported for both bots, including the FLOOD_WAIT error on bot 10.
	leaser.mu.Lock()
	var sawFlood bool
	for _, repErr := range leaser.reports[10] {
		if tgerr.IsCode(repErr, 420) {
			sawFlood = true
		}
	}
	bot20Reports := len(leaser.reports[20])
	leaser.mu.Unlock()
	if !sawFlood {
		t.Fatal("expected FLOOD_WAIT error to be reported to AccountHealthReporter for bot 10")
	}
	if bot20Reports == 0 {
		t.Fatal("expected success telemetry to be reported for bot 20")
	}

	if err := session.Close(); err != nil {
		t.Fatalf("session.Close: %v", err)
	}
	if leaser.activeLoad(10) != 0 || leaser.activeLoad(20) != 0 {
		t.Fatalf("leaked active load after close: bot10=%d bot20=%d", leaser.activeLoad(10), leaser.activeLoad(20))
	}
}

func TestDownloadClientPoolMultiBotDeduplicatesWhenFewerBotsExist(t *testing.T) {
	ctx := context.Background()
	runner := newAccountLeaserStub(42)
	pool := newTestDownloadClientPool(t, runner, DownloadClientPoolConfig{
		ReadBuffers:      8,
		ReadParallel:     4,
		MaxBotsPerStream: 4,
	})

	session, err := pool.OpenDownloadSession(ctx, 7)
	if err != nil {
		t.Fatalf("OpenDownloadSession: %v", err)
	}
	gotdSess := session.(*gotdDownloadSession)
	if len(gotdSess.stripes) != 1 {
		t.Fatalf("stripes = %d, want 1 when only 1 account exists", len(gotdSess.stripes))
	}
	if err := session.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if runner.activeLoad(42) != 0 {
		t.Fatalf("activeLoad = %d, want 0", runner.activeLoad(42))
	}
}

func TestBatchDocumentSizesCachesLocationAndDCID(t *testing.T) {
	ctx := WithClientID(context.Background(), 5)
	c := cache.NewMemoryCache(1024)
	invoker := telegram.InvokeFunc(func(_ context.Context, input bin.Encoder, output bin.Decoder) error {
		switch input.(type) {
		case *tg.ChannelsGetChannelsRequest:
			output.(*tg.MessagesChatsBox).Chats = &tg.MessagesChats{
				Chats: []tg.ChatClass{&tg.Channel{ID: 12, AccessHash: 34, Broadcast: true}},
			}
			return nil
		case *tg.ChannelsGetMessagesRequest:
			output.(*tg.MessagesMessagesBox).Messages = &tg.MessagesChannelMessages{
				Messages: []tg.MessageClass{&tg.Message{
					ID: 101,
					Media: &tg.MessageMediaDocument{
						Document: &tg.Document{
							ID:            999,
							AccessHash:    888,
							FileReference: []byte("ref"),
							Size:          4096,
							DCID:          5,
						},
					},
				}},
			}
			return nil
		default:
			return fmt.Errorf("unexpected RPC %T", input)
		}
	})

	sizes, err := batchDocumentSizes(ctx, tg.NewClient(invoker), 12, []int64{101}, c)
	if err != nil {
		t.Fatalf("batchDocumentSizes: %v", err)
	}
	if sizes[101] != 4096 {
		t.Fatalf("size = %d, want 4096", sizes[101])
	}

	// Subsequent fetchDocumentLocation must hit cache (nil api proves zero RPCs).
	loc, size, dcID, err := fetchDocumentLocation(ctx, nil, 12, 101, c)
	if err != nil {
		t.Fatalf("fetchDocumentLocation from cache: %v", err)
	}
	if loc == nil || loc.ID != 999 || size != 4096 || dcID != 5 {
		t.Fatalf("cached entry = (%+v, size=%d, dc=%d), want (id=999, size=4096, dc=5)", loc, size, dcID)
	}
}
