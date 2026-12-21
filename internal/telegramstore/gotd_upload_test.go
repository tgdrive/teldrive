package telegramstore

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/cache"
)

type interruptedUploadRunner struct {
	cancel context.CancelCauseFunc
	cause  error
}

func (r interruptedUploadRunner) Run(context.Context, int64, Operation, func(context.Context, *tg.Client) error) error {
	if r.cause != nil {
		r.cancel(r.cause)
	}
	// Model a runner that returns nil without completing the upload callback.
	return nil
}

func TestGotdUploadWithoutCompletedCallback(t *testing.T) {
	for _, cause := range []error{nil, context.Canceled, context.DeadlineExceeded} {
		name := "no callback"
		if cause != nil {
			name = cause.Error()
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancelCause(context.Background())
			defer cancel(nil)
			storage := NewGotdStorage(interruptedUploadRunner{cancel: cancel, cause: cause}, nil)
			part, err := storage.Upload(ctx, UploadRequest{
				UserID: 1, ChannelID: 2, Name: "part", Size: 4, Reader: strings.NewReader("data"),
			})
			want := cause
			if want == nil {
				want = ErrClientUnavailable
			}
			if !errors.Is(err, want) || errors.Is(err, ErrMessageNotFound) {
				t.Fatalf("Upload() = %v, want %v, not ErrMessageNotFound", err, want)
			}
			if part != (StoredPart{}) {
				t.Fatalf("Upload() returned a stored part on failure: %+v", part)
			}
		})
	}
}

type channelHashInvoker struct {
	getChannelCalls atomic.Int32
	sendMediaCalls  atomic.Int32
	uploadPartCalls atomic.Int32
	accessHash      atomic.Int64
	staleHash       int64
}

func (i *channelHashInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.ChannelsGetChannelsRequest:
		i.getChannelCalls.Add(1)
		ch := req.ID[0].(*tg.InputChannel)
		box := output.(*tg.MessagesChatsBox)
		channel := &tg.Channel{ID: ch.ChannelID}
		channel.SetAccessHash(i.accessHash.Load())
		box.Chats = &tg.MessagesChats{
			Chats: []tg.ChatClass{channel},
		}
		return nil
	case *tg.UploadSaveFilePartRequest:
		i.uploadPartCalls.Add(1)
		box := output.(*tg.BoolBox)
		box.Bool = &tg.BoolTrue{}
		return nil
	case *tg.MessagesSendMediaRequest:
		i.sendMediaCalls.Add(1)
		peer := req.Peer.(*tg.InputPeerChannel)
		if i.staleHash != 0 && peer.AccessHash == i.staleHash {
			return tgerr.New(400, "CHANNEL_INVALID")
		}
		box := output.(*tg.UpdatesBox)
		box.Updates = &tg.Updates{
			Updates: []tg.UpdateClass{
				&tg.UpdateNewChannelMessage{
					Message: &tg.Message{
						ID: 42,
						Media: &tg.MessageMediaDocument{
							Document: &tg.Document{Size: 4},
						},
					},
				},
			},
		}
		return nil
	default:
		return errors.New("unexpected RPC")
	}
}

type staticUploadRunner struct {
	clientID int64
	api      *tg.Client
}

func (r staticUploadRunner) Run(ctx context.Context, _ int64, _ Operation, fn func(context.Context, *tg.Client) error) error {
	return fn(WithClientID(ctx, r.clientID), r.api)
}

func TestCachedInputChannelCachesPerClientAndEvicts(t *testing.T) {
	t.Parallel()

	invoker := &channelHashInvoker{}
	invoker.accessHash.Store(111)
	api := tg.NewClient(invoker)
	c := cache.NewMemoryCache(100)

	ctx1 := WithClientID(context.Background(), 10)
	ch, err := cachedInputChannel(ctx1, api, 500, c)
	if err != nil || ch.AccessHash != 111 {
		t.Fatalf("first cachedInputChannel() = (%+v, %v), want hash 111", ch, err)
	}
	ch, err = cachedInputChannel(ctx1, api, 500, c)
	if err != nil || ch.AccessHash != 111 {
		t.Fatalf("second cachedInputChannel() = (%+v, %v), want cached hash 111", ch, err)
	}
	if got := invoker.getChannelCalls.Load(); got != 1 {
		t.Fatalf("ChannelsGetChannels calls = %d, want 1", got)
	}

	// Different client ID must have its own cache entry.
	invoker.accessHash.Store(222)
	ctx2 := WithClientID(context.Background(), 20)
	ch, err = cachedInputChannel(ctx2, api, 500, c)
	if err != nil || ch.AccessHash != 222 {
		t.Fatalf("other client cachedInputChannel() = (%+v, %v), want hash 222", ch, err)
	}
	if got := invoker.getChannelCalls.Load(); got != 2 {
		t.Fatalf("ChannelsGetChannels calls = %d, want 2", got)
	}

	// Evicting client 10 forces a refresh on the next lookup.
	invoker.accessHash.Store(333)
	evictInputChannel(ctx1, 500, c)
	ch, err = cachedInputChannel(ctx1, api, 500, c)
	if err != nil || ch.AccessHash != 333 {
		t.Fatalf("refreshed cachedInputChannel() = (%+v, %v), want hash 333", ch, err)
	}
	if got := invoker.getChannelCalls.Load(); got != 3 {
		t.Fatalf("ChannelsGetChannels calls = %d, want 3", got)
	}
}

func TestGotdUploadUsesCachedChannelHashAndRetriesStaleHash(t *testing.T) {
	t.Parallel()

	invoker := &channelHashInvoker{staleHash: 111}
	invoker.accessHash.Store(999)
	api := tg.NewClient(invoker)
	c := cache.NewMemoryCache(100)

	// Seed a stale cached access hash for client 7, channel 500.
	_ = c.Set(context.Background(), cache.Key("telegram", "channel", int64(7), int64(500)), int64(111), channelAccessHashCacheTTL)

	storage := NewGotdStorage(staticUploadRunner{clientID: 7, api: api}, c)
	part, err := storage.Upload(context.Background(), UploadRequest{
		UserID: 1, ChannelID: 500, Name: "part.bin", Size: 4, Reader: strings.NewReader("data"), Threads: 1,
	})
	if err != nil {
		t.Fatalf("Upload() error = %v", err)
	}
	if part.MessageID != 42 || part.Size != 4 {
		t.Fatalf("Upload() part = %+v, want MessageID=42 Size=4", part)
	}
	if got := invoker.uploadPartCalls.Load(); got != 1 {
		t.Fatalf("upload part calls = %d, want 1 (must not re-upload bytes on stale hash)", got)
	}
	if got := invoker.getChannelCalls.Load(); got != 1 {
		t.Fatalf("ChannelsGetChannels calls = %d, want 1 (refresh after CHANNEL_INVALID)", got)
	}
	if got := invoker.sendMediaCalls.Load(); got != 2 {
		t.Fatalf("MessagesSendMedia calls = %d, want 2 (initial stale + retry)", got)
	}

	// Second upload reuses refreshed hash 999 with zero ChannelsGetChannels calls.
	_, err = storage.Upload(context.Background(), UploadRequest{
		UserID: 1, ChannelID: 500, Name: "part2.bin", Size: 4, Reader: strings.NewReader("data"), Threads: 1,
	})
	if err != nil {
		t.Fatalf("second Upload() error = %v", err)
	}
	if got := invoker.getChannelCalls.Load(); got != 1 {
		t.Fatalf("ChannelsGetChannels calls after second upload = %d, want 1", got)
	}
}

type deletedChannelInvoker struct {
	getChannelErr     error
	deleteMessagesErr error
	deleteChannelErr  error
	getHistoryErr     error
	getChannelCalls   atomic.Int32
	deleteMsgCalls    atomic.Int32
	deleteChanCalls   atomic.Int32
	getHistoryCalls   atomic.Int32
}

func (i *deletedChannelInvoker) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	switch req := input.(type) {
	case *tg.ChannelsGetChannelsRequest:
		i.getChannelCalls.Add(1)
		if i.getChannelErr != nil {
			return i.getChannelErr
		}
		ch := req.ID[0].(*tg.InputChannel)
		box := output.(*tg.MessagesChatsBox)
		channel := &tg.Channel{ID: ch.ChannelID}
		channel.SetAccessHash(555)
		box.Chats = &tg.MessagesChats{Chats: []tg.ChatClass{channel}}
		return nil
	case *tg.ChannelsDeleteMessagesRequest:
		i.deleteMsgCalls.Add(1)
		if i.deleteMessagesErr != nil {
			return i.deleteMessagesErr
		}
		box := output.(*tg.MessagesAffectedMessages)
		box.Pts = 1
		return nil
	case *tg.ChannelsDeleteChannelRequest:
		i.deleteChanCalls.Add(1)
		if i.deleteChannelErr != nil {
			return i.deleteChannelErr
		}
		box := output.(*tg.UpdatesBox)
		box.Updates = &tg.Updates{}
		return nil
	case *tg.MessagesGetHistoryRequest:
		i.getHistoryCalls.Add(1)
		if i.getHistoryErr != nil {
			return i.getHistoryErr
		}
		box := output.(*tg.MessagesMessagesBox)
		box.Messages = &tg.MessagesMessages{}
		return nil
	default:
		return errors.New("unexpected RPC")
	}
}

func TestGotdDeletedChannelHandling(t *testing.T) {
	t.Parallel()

	for _, rpcType := range []string{"CHANNEL_INVALID", "CHANNEL_PRIVATE"} {
		t.Run(rpcType, func(t *testing.T) {
			t.Parallel()
			rpcErr := tgerr.New(400, rpcType)

			t.Run("DeleteMessages_uncached", func(t *testing.T) {
				invoker := &deletedChannelInvoker{getChannelErr: rpcErr}
				storage := NewGotdStorage(staticUploadRunner{clientID: 1, api: tg.NewClient(invoker)}, cache.NewMemoryCache(1024))
				if err := storage.DeleteMessages(context.Background(), 10, 500, []int64{1, 2}); err != nil {
					t.Fatalf("DeleteMessages() error = %v, want nil for deleted channel", err)
				}
			})

			t.Run("DeleteMessages_stale_cached_hash", func(t *testing.T) {
				invoker := &deletedChannelInvoker{getChannelErr: rpcErr, deleteMessagesErr: rpcErr}
				c := cache.NewMemoryCache(1024)
				_ = c.Set(context.Background(), cache.Key("telegram", "channel", int64(1), int64(500)), int64(111), channelAccessHashCacheTTL)
				storage := NewGotdStorage(staticUploadRunner{clientID: 1, api: tg.NewClient(invoker)}, c)
				if err := storage.DeleteMessages(context.Background(), 10, 500, []int64{1, 2}); err != nil {
					t.Fatalf("DeleteMessages() with stale hash error = %v, want nil for deleted channel", err)
				}
				if invoker.deleteMsgCalls.Load() != 1 || invoker.getChannelCalls.Load() != 1 {
					t.Fatalf("calls deleteMsg=%d getChannel=%d, want 1 and 1", invoker.deleteMsgCalls.Load(), invoker.getChannelCalls.Load())
				}
			})

			t.Run("DeleteChannel", func(t *testing.T) {
				invoker := &deletedChannelInvoker{getChannelErr: rpcErr}
				storage := NewGotdStorage(staticUploadRunner{clientID: 1, api: tg.NewClient(invoker)}, cache.NewMemoryCache(1024))
				if err := storage.DeleteChannel(context.Background(), 10, 500); err != nil {
					t.Fatalf("DeleteChannel() error = %v, want nil for deleted channel", err)
				}
			})

			t.Run("DeleteChannel_deleted_during_rpc", func(t *testing.T) {
				invoker := &deletedChannelInvoker{deleteChannelErr: rpcErr}
				storage := NewGotdStorage(staticUploadRunner{clientID: 1, api: tg.NewClient(invoker)}, cache.NewMemoryCache(1024))
				if err := storage.DeleteChannel(context.Background(), 10, 500); err != nil {
					t.Fatalf("DeleteChannel() error = %v, want nil when RPC reports %s", err, rpcType)
				}
			})

			t.Run("InviteBot_returns_ErrInvalidChannel", func(t *testing.T) {
				invoker := &deletedChannelInvoker{getChannelErr: rpcErr}
				storage := NewGotdStorage(staticUploadRunner{clientID: 1, api: tg.NewClient(invoker)}, cache.NewMemoryCache(1024))
				err := storage.InviteBot(context.Background(), 10, 500, "mybot")
				if !errors.Is(err, ErrInvalidChannel) {
					t.Fatalf("InviteBot() error = %v, want ErrInvalidChannel", err)
				}
				if !tgerr.Is(err, rpcType) {
					t.Fatalf("InviteBot() error = %v, want wrapped %s", err, rpcType)
				}
			})

			t.Run("ListDocumentMessages_stale_cached_hash_returns_ErrInvalidChannel", func(t *testing.T) {
				invoker := &deletedChannelInvoker{getChannelErr: rpcErr, getHistoryErr: rpcErr}
				c := cache.NewMemoryCache(1024)
				_ = c.Set(context.Background(), cache.Key("telegram", "channel", int64(1), int64(500)), int64(111), channelAccessHashCacheTTL)
				storage := NewGotdStorage(staticUploadRunner{clientID: 1, api: tg.NewClient(invoker)}, c)
				_, err := storage.ListDocumentMessages(context.Background(), ListDocumentMessagesRequest{UserID: 10, ChannelID: 500, Limit: 10})
				if !errors.Is(err, ErrInvalidChannel) {
					t.Fatalf("ListDocumentMessages() error = %v, want ErrInvalidChannel", err)
				}
			})
		})
	}
}
