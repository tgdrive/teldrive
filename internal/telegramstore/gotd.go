package telegramstore

import (
	"context"
	cryptorand "crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/gotd/td/telegram/message"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/tgdrive/teldrive/v2/internal/cache"
)

const (
	defaultUploadThreads        = 4
	telegramUploadPart          = 512 * 1024
	telegramReadChunk           = 1024 * 1024
	telegramReadAlign           = 4 * 1024
	defaultTelegramReadBuffers  = 32
	defaultTelegramReadParallel = 4
	defaultTelegramReadTimeout  = 30 * time.Second
	defaultTelegramHedgeDelay   = 5 * time.Second
	defaultTelegramReadAttempts = 3
	deleteBatchSize             = 100
)

// Runner owns Telegram authentication, client lifetime, bot selection, retry,
// rate-limit, and flood-wait middleware. The callback is invoked only while the
// underlying gotd client is running.
type Runner interface {
	Run(ctx context.Context, userID int64, operation Operation, fn func(context.Context, *tg.Client) error) error
}

// BotProvider resolves the upload bots that must be members of newly created
// storage channels. Returning an empty list is valid for user-only deployments.
type BotProvider interface {
	ChannelBots(ctx context.Context, userID int64, api *tg.Client) ([]tg.InputUserClass, error)
}

type GotdStorage struct {
	runner               Runner
	botProvider          BotProvider
	downloadPool         *DownloadClientPool
	downloadReadBuffers  int
	downloadReadParallel int
	globalCache          cache.Cacher
}

type GotdStorageOption func(*GotdStorage)

func WithBotProvider(provider BotProvider) GotdStorageOption {
	return func(storage *GotdStorage) { storage.botProvider = provider }
}

func WithDownloadClientPool(pool *DownloadClientPool) GotdStorageOption {
	return func(storage *GotdStorage) { storage.downloadPool = pool }
}

func WithDownloadReadBuffers(buffers int) GotdStorageOption {
	return func(storage *GotdStorage) {
		if buffers > 0 {
			storage.downloadReadBuffers = buffers
		}
	}
}

func WithDownloadReadParallel(parallel int) GotdStorageOption {
	return func(storage *GotdStorage) {
		if parallel > 0 {
			storage.downloadReadParallel = parallel
		}
	}
}

func NewGotdStorage(runner Runner, c cache.Cacher, options ...GotdStorageOption) *GotdStorage {
	storage := &GotdStorage{runner: runner, globalCache: c, downloadReadBuffers: defaultTelegramReadBuffers, downloadReadParallel: defaultTelegramReadParallel}
	for _, option := range options {
		if option != nil {
			option(storage)
		}
	}
	return storage
}

func (s *GotdStorage) Upload(ctx context.Context, request UploadRequest) (StoredPart, error) {
	if s.runner == nil || request.UserID <= 0 || request.ChannelID == 0 || request.Reader == nil || request.Size < 0 || strings.TrimSpace(request.Name) == "" {
		return StoredPart{}, ErrInvalidRequest
	}
	threads := request.Threads
	if threads <= 0 {
		threads = defaultUploadThreads
	}

	var stored StoredPart
	err := s.runUpload(ctx, request.UserID, threads, func(runCtx context.Context, api *tg.Client) error {
		channel, err := cachedInputChannel(runCtx, api, request.ChannelID, s.globalCache)
		if err != nil {
			return err
		}
		uploaded, err := uploader.NewUploader(api).
			WithThreads(threads).
			WithPartSize(telegramUploadPart).
			Upload(runCtx, uploader.NewUpload(request.Name, request.Reader, request.Size))
		if err != nil {
			return fmt.Errorf("upload Telegram document bytes: %w", err)
		}

		document := message.UploadedDocument(uploaded).Filename(request.Name).ForceFile(true)
		response, err := message.NewSender(api).
			To(&tg.InputPeerChannel{ChannelID: channel.ChannelID, AccessHash: channel.AccessHash}).
			Media(runCtx, document)
		if err != nil && s.globalCache != nil && isStaleChannelAccessError(err) {
			evictInputChannel(runCtx, request.ChannelID, s.globalCache)
			if refreshed, refreshErr := cachedInputChannel(runCtx, api, request.ChannelID, s.globalCache); refreshErr == nil {
				channel = refreshed
				response, err = message.NewSender(api).
					To(&tg.InputPeerChannel{ChannelID: channel.ChannelID, AccessHash: channel.AccessHash}).
					Media(runCtx, document)
			}
		}
		if err != nil {
			return fmt.Errorf("publish Telegram document message: %w", err)
		}
		messageID, documentSize, err := uploadedMessage(response)
		if err != nil {
			return err
		}
		if documentSize != request.Size {
			return fmt.Errorf("%w: got %d, want %d", ErrSizeMismatch, documentSize, request.Size)
		}
		stored = StoredPart{ChannelID: request.ChannelID, MessageID: messageID, Size: documentSize}
		return nil
	})
	if err != nil {
		return StoredPart{}, err
	}
	if stored.MessageID == 0 {
		if cause := context.Cause(ctx); cause != nil {
			return StoredPart{}, cause
		}
		return StoredPart{}, fmt.Errorf("Telegram upload ended without a stored document: %w", ErrClientUnavailable)
	}
	return stored, nil
}

func (s *GotdStorage) runUpload(ctx context.Context, userID int64, threads int, fn func(context.Context, *tg.Client) error) error {
	return runWithConnections(ctx, s.runner, userID, OperationUpload, threads, fn)
}

func (s *GotdStorage) Metadata(ctx context.Context, request MetadataRequest) (StoredPart, error) {
	if s.runner == nil || request.UserID <= 0 || request.ChannelID == 0 || request.MessageID < 0 {
		return StoredPart{}, ErrInvalidRequest
	}
	var stored StoredPart
	err := s.runner.Run(ctx, request.UserID, OperationDownload, func(runCtx context.Context, api *tg.Client) error {
		_, size, _, err := fetchDocumentLocation(runCtx, api, request.ChannelID, request.MessageID, s.globalCache)
		if err != nil {
			return err
		}
		stored = StoredPart{ChannelID: request.ChannelID, MessageID: request.MessageID, Size: size}
		return nil
	})
	if err != nil {
		return StoredPart{}, err
	}
	return stored, nil
}

func (s *GotdStorage) BatchMetadata(ctx context.Context, userID, channelID int64, messageIDs []int64) (map[int64]int64, error) {
	if s.runner == nil || userID <= 0 || channelID == 0 || len(messageIDs) == 0 {
		return map[int64]int64{}, nil
	}
	var sizes map[int64]int64
	err := s.runner.Run(ctx, userID, OperationDownload, func(runCtx context.Context, api *tg.Client) error {
		var err error
		sizes, err = batchDocumentSizes(runCtx, api, channelID, messageIDs, s.globalCache)
		return err
	})
	if err != nil {
		return nil, err
	}
	return sizes, nil
}

func (s *GotdStorage) OpenRange(ctx context.Context, request RangeRequest) (io.ReadCloser, error) {
	if s.runner == nil || request.UserID <= 0 || request.ChannelID == 0 || request.MessageID <= 0 || request.Offset < 0 || request.Length < -1 {
		return nil, ErrInvalidRequest
	}
	streamCtx, cancel := context.WithCancel(ctx)
	reader := newTelegramRangeReader(streamCtx, cancel, s.downloadReadBuffers, s.downloadReadParallel)
	go func() {
		err := runWithConnections(streamCtx, s.runner, request.UserID, OperationDownload, s.downloadReadParallel, func(runCtx context.Context, api *tg.Client) error {
			location, documentSize, dcID, err := fetchDocumentLocation(runCtx, api, request.ChannelID, request.MessageID, s.globalCache)
			if err != nil {
				return err
			}
			refresh := func(refreshCtx context.Context) (*tg.InputDocumentFileLocation, error) {
				refreshed, _, _, refreshErr := refreshDocumentLocation(refreshCtx, api, request.ChannelID, request.MessageID, s.globalCache)
				return refreshed, refreshErr
			}
			return fillRangeWithLocation(WithTargetDC(runCtx, dcID), api, request, reader, location, documentSize, refresh)
		})
		reader.finish(err)
	}()
	return reader, nil
}

func fillRangeWithLocation(ctx context.Context, api *tg.Client, request RangeRequest, reader *telegramRangeReader, location *tg.InputDocumentFileLocation, documentSize int64, refresh func(context.Context) (*tg.InputDocumentFileLocation, error)) error {
	dcID, _ := targetDC(ctx)
	var refreshWithDC func(context.Context) (*tg.InputDocumentFileLocation, int, error)
	if refresh != nil {
		refreshWithDC = func(refreshCtx context.Context) (*tg.InputDocumentFileLocation, int, error) {
			refreshed, err := refresh(refreshCtx)
			return refreshed, dcID, err
		}
	}
	return fillRangeWithTargets(ctx, []*rangeDownloadTarget{{
		api:      api,
		dcID:     dcID,
		location: location,
		refresh:  refreshWithDC,
	}}, request, reader, documentSize)
}

func fillRangeWithTargets(ctx context.Context, targets []*rangeDownloadTarget, request RangeRequest, reader *telegramRangeReader, documentSize int64) error {
	if request.Offset > documentSize {
		return io.EOF
	}
	remaining := request.Length
	if remaining < 0 || request.Offset+remaining > documentSize {
		remaining = documentSize - request.Offset
	}
	return reader.fillTargets(ctx, targets, request.Offset, remaining)
}

type downloadStripe struct {
	accountID int64
	clientID  int64
	clientFn  func() (*tg.Client, error)
	reportFn  func(latency time.Duration, err error)
}

type rangeDownloadTarget struct {
	api        *tg.Client
	dcID       int
	location   *tg.InputDocumentFileLocation
	locationMu sync.RWMutex
	refreshMu  sync.Mutex
	refresh    func(context.Context) (*tg.InputDocumentFileLocation, int, error)
	report     func(latency time.Duration, err error)
}

type gotdDownloadSession struct {
	ctx                  context.Context
	cancel               context.CancelFunc
	ready                chan struct{}
	done                 chan struct{}
	api                  *tg.Client
	err                  error
	clientFn             func() (*tg.Client, error)
	closeFn              func() error
	reportFn             func(latency time.Duration, err error)
	stripes              []downloadStripe
	close                sync.Once
	mu                   sync.Mutex
	downloadReadBuffers  int
	downloadReadParallel int
	clientID             int64

	globalCache cache.Cacher
}

type cachedDocumentLocation struct {
	Location *tg.InputDocumentFileLocation `msgpack:"location"`
	Size     int64                         `msgpack:"size"`
	DCID     int                           `msgpack:"dc_id"`
}

func fetchDocumentLocation(ctx context.Context, api *tg.Client, channelID, messageID int64, c cache.Cacher) (*tg.InputDocumentFileLocation, int64, int, error) {
	clientID, ok := ClientID(ctx)
	if c == nil || !ok {
		return documentLocation(ctx, api, channelID, messageID, nil)
	}
	gk := cache.Key("telegram", "document", clientID, channelID, messageID)
	result, err := cache.Fetch(ctx, c, gk, 4*time.Hour, func() (cachedDocumentLocation, error) {
		loc, size, dcID, err := documentLocation(ctx, api, channelID, messageID, c)
		if err != nil {
			return cachedDocumentLocation{}, err
		}
		return cachedDocumentLocation{Location: loc, Size: size, DCID: dcID}, nil
	})
	if err != nil {
		return nil, 0, 0, err
	}
	return result.Location, result.Size, result.DCID, nil
}

func refreshDocumentLocation(ctx context.Context, api *tg.Client, channelID, messageID int64, c cache.Cacher) (*tg.InputDocumentFileLocation, int64, int, error) {
	clientID, ok := ClientID(ctx)
	if c != nil && ok {
		_ = c.Delete(ctx, cache.Key("telegram", "document", clientID, channelID, messageID))
	}
	return fetchDocumentLocation(ctx, api, channelID, messageID, c)
}
func (s *GotdStorage) OpenDownloadSession(ctx context.Context, userID int64) (DownloadSession, error) {
	if s == nil || s.runner == nil || userID <= 0 {
		return nil, ErrInvalidRequest
	}
	if s.downloadPool != nil && !IsAttachmentDownload(ctx) {
		return s.downloadPool.OpenDownloadSession(ctx, userID)
	}
	sessionCtx, cancel := context.WithCancel(ctx)
	session := &gotdDownloadSession{
		ctx: sessionCtx, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{}),
		downloadReadBuffers:  s.downloadReadBuffers,
		downloadReadParallel: s.downloadReadParallel,
		globalCache:          s.globalCache,
	}
	go func() {
		err := runWithConnections(sessionCtx, s.runner, userID, OperationDownload, s.downloadReadParallel, func(runCtx context.Context, api *tg.Client) error {
			session.mu.Lock()
			session.api = api
			session.clientID, _ = ClientID(runCtx)
			session.mu.Unlock()
			close(session.ready)
			<-runCtx.Done()
			return runCtx.Err()
		})
		session.mu.Lock()
		session.err = err
		session.mu.Unlock()
		close(session.done)
	}()
	select {
	case <-session.ready:
		return session, nil
	case <-session.done:
		session.mu.Lock()
		err := session.err
		session.mu.Unlock()
		cancel()
		if err == nil {
			err = ErrClientUnavailable
		}
		return nil, err
	case <-ctx.Done():
		cancel()
		return nil, ctx.Err()
	}
}

func (s *gotdDownloadSession) Metadata(ctx context.Context, request MetadataRequest) (StoredPart, error) {
	api, err := s.client()
	if err != nil {
		return StoredPart{}, err
	}
	_, size, _, err := s.documentLocation(ctx, api, request.ChannelID, request.MessageID)
	if err != nil {
		return StoredPart{}, err
	}
	return StoredPart{ChannelID: request.ChannelID, MessageID: request.MessageID, Size: size}, nil
}

func (s *gotdDownloadSession) BatchMetadata(ctx context.Context, channelID int64, messageIDs []int64) (map[int64]int64, error) {
	if len(messageIDs) == 0 {
		return map[int64]int64{}, nil
	}
	api, err := s.client()
	if err != nil {
		return nil, err
	}
	ctx = WithClientID(ctx, s.clientID)
	sizes, err := batchDocumentSizes(ctx, api, channelID, messageIDs, s.globalCache)
	if err != nil {
		return nil, err
	}
	return sizes, nil
}

func (s *gotdDownloadSession) OpenRange(ctx context.Context, request RangeRequest) (io.ReadCloser, error) {
	if len(s.stripes) <= 1 {
		api, err := s.client()
		if err != nil {
			return nil, err
		}
		streamCtx, cancel := context.WithCancel(ctx)
		reader := newTelegramRangeReader(streamCtx, cancel, s.downloadReadBuffers, s.downloadReadParallel)
		go func() {
			location, size, dcID, locationErr := s.documentLocation(streamCtx, api, request.ChannelID, request.MessageID)
			if locationErr != nil {
				reader.finish(locationErr)
				return
			}
			target := &rangeDownloadTarget{
				api:      api,
				dcID:     dcID,
				location: location,
				refresh: func(refreshCtx context.Context) (*tg.InputDocumentFileLocation, int, error) {
					refreshed, _, refreshedDC, refreshErr := s.refreshDocumentLocation(refreshCtx, api, request.ChannelID, request.MessageID)
					return refreshed, refreshedDC, refreshErr
				},
				report: s.reportFn,
			}
			reader.finish(fillRangeWithTargets(streamCtx, []*rangeDownloadTarget{target}, request, reader, size))
		}()
		return reader, nil
	}

	// Verify at least one stripe is currently available before launching the reader.
	var preflightErr error
	hasAvailable := false
	for _, stripe := range s.stripes {
		if _, err := stripe.clientFn(); err == nil {
			hasAvailable = true
			break
		} else if preflightErr == nil {
			preflightErr = err
		}
	}
	if !hasAvailable {
		if preflightErr == nil {
			preflightErr = ErrClientUnavailable
		}
		return nil, preflightErr
	}
	streamCtx, cancel := context.WithCancel(ctx)
	reader := newTelegramRangeReader(streamCtx, cancel, s.downloadReadBuffers, s.downloadReadParallel)
	go func() {
		var wg sync.WaitGroup
		resolved := make([]*rangeDownloadTarget, len(s.stripes))
		sizes := make([]int64, len(s.stripes))
		errs := make([]error, len(s.stripes))
		for i, stripe := range s.stripes {
			wg.Add(1)
			go func(idx int, st downloadStripe) {
				defer wg.Done()
				stripeAPI, apiErr := st.clientFn()
				if apiErr != nil {
					errs[idx] = apiErr
					return
				}
				loc, docSize, dcID, locErr := fetchDocumentLocation(WithClientID(streamCtx, st.clientID), stripeAPI, request.ChannelID, request.MessageID, s.globalCache)
				if locErr != nil {
					errs[idx] = locErr
					return
				}
				sizes[idx] = docSize
				resolved[idx] = &rangeDownloadTarget{
					api:      stripeAPI,
					dcID:     dcID,
					location: loc,
					refresh: func(refreshCtx context.Context) (*tg.InputDocumentFileLocation, int, error) {
						refreshed, _, refreshedDC, refreshErr := refreshDocumentLocation(WithClientID(refreshCtx, st.clientID), stripeAPI, request.ChannelID, request.MessageID, s.globalCache)
						return refreshed, refreshedDC, refreshErr
					},
					report: st.reportFn,
				}
			}(i, stripe)
		}
		wg.Wait()

		targets := make([]*rangeDownloadTarget, 0, len(s.stripes))
		var documentSize int64
		var firstErr error
		for i, t := range resolved {
			if t != nil {
				if len(targets) == 0 {
					documentSize = sizes[i]
				}
				targets = append(targets, t)
			} else if firstErr == nil && errs[i] != nil {
				firstErr = errs[i]
			}
		}
		if len(targets) == 0 {
			if firstErr == nil {
				firstErr = ErrClientUnavailable
			}
			reader.finish(firstErr)
			return
		}
		reader.finish(fillRangeWithTargets(streamCtx, targets, request, reader, documentSize))
	}()
	return reader, nil
}

func (s *gotdDownloadSession) documentLocation(ctx context.Context, api *tg.Client, channelID, messageID int64) (*tg.InputDocumentFileLocation, int64, int, error) {
	return fetchDocumentLocation(WithClientID(ctx, s.clientID), api, channelID, messageID, s.globalCache)
}

func (s *gotdDownloadSession) refreshDocumentLocation(ctx context.Context, api *tg.Client, channelID, messageID int64) (*tg.InputDocumentFileLocation, int64, int, error) {
	return refreshDocumentLocation(WithClientID(ctx, s.clientID), api, channelID, messageID, s.globalCache)
}

// PartPrefetcher is an optional DownloadSession capability that warms cached
// Telegram document locations and DC IDs for upcoming file parts in the
// background so part-boundary transitions avoid a synchronous resolution stall.
type PartPrefetcher interface {
	PrefetchPart(ctx context.Context, channelID, messageID int64)
}

func (s *gotdDownloadSession) PrefetchPart(ctx context.Context, channelID, messageID int64) {
	if s == nil || channelID == 0 || messageID <= 0 || s.globalCache == nil {
		return
	}
	if len(s.stripes) > 1 {
		for _, stripe := range s.stripes {
			st := stripe
			go func() {
				stripeAPI, err := st.clientFn()
				if err != nil {
					return
				}
				prefetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
				defer cancel()
				_, _, _, _ = fetchDocumentLocation(WithClientID(prefetchCtx, st.clientID), stripeAPI, channelID, messageID, s.globalCache)
			}()
		}
		return
	}
	api, err := s.client()
	if err != nil {
		return
	}
	go func() {
		prefetchCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		_, _, _, _ = s.documentLocation(prefetchCtx, api, channelID, messageID)
	}()
}

func (s *gotdDownloadSession) client() (*tg.Client, error) {
	if s.clientFn != nil {
		return s.clientFn()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.api == nil {
		if s.err != nil {
			return nil, s.err
		}
		return nil, ErrClientUnavailable
	}
	return s.api, nil
}

func (s *gotdDownloadSession) Close() error {
	var err error
	s.close.Do(func() {
		if s.closeFn != nil {
			err = s.closeFn()
			return
		}
		s.cancel()
		<-s.done
	})
	return err
}

type telegramRangeReader struct {
	ctx        context.Context
	cancel     context.CancelFunc
	buffers    chan *telegramRangeBuffer
	done       chan struct{}
	cur        *telegramRangeBuffer
	readErr    error
	finishOnce sync.Once
	closeOnce  sync.Once
	mu         sync.Mutex
	parallel   int
	timeout    time.Duration
	hedgeDelay time.Duration
	attempts   int
}

type telegramRangeBuffer struct {
	buf []byte
	off int
}

var telegramRangeBufferPool = sync.Pool{
	New: func() any {
		return &telegramRangeBuffer{}
	},
}

func getTelegramRangeBuffer(buf []byte) *telegramRangeBuffer {
	b := telegramRangeBufferPool.Get().(*telegramRangeBuffer)
	b.buf = buf
	b.off = 0
	return b
}

func putTelegramRangeBuffer(b *telegramRangeBuffer) {
	if b == nil {
		return
	}
	b.buf = nil
	b.off = 0
	telegramRangeBufferPool.Put(b)
}

type telegramReadPlan struct {
	offset int64
	limit  int
	skip   int
	length int
}

func newTelegramRangeReader(ctx context.Context, cancel context.CancelFunc, buffers, parallel int) *telegramRangeReader {
	if buffers <= 0 {
		buffers = defaultTelegramReadBuffers
	}
	if parallel <= 0 {
		parallel = defaultTelegramReadParallel
	}
	return &telegramRangeReader{
		ctx: ctx, cancel: cancel, parallel: parallel,
		timeout: defaultTelegramReadTimeout, hedgeDelay: defaultTelegramHedgeDelay,
		attempts: defaultTelegramReadAttempts,
		buffers:  make(chan *telegramRangeBuffer, buffers), done: make(chan struct{}),
	}
}

func (r *telegramRangeReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if r.cur == nil || r.cur.empty() {
		if r.cur != nil {
			putTelegramRangeBuffer(r.cur)
			r.cur = nil
		}
		select {
		case buf, ok := <-r.buffers:
			if !ok {
				r.mu.Lock()
				err := r.readErr
				r.mu.Unlock()
				// A Canceled the reader did not cause is a failed fetch.
				if err != nil && errors.Is(err, context.Canceled) && r.ctx.Err() == nil {
					return 0, fmt.Errorf("%w: %v", io.ErrUnexpectedEOF, err)
				}
				if err != nil && !errors.Is(err, context.Canceled) {
					return 0, err
				}
				return 0, io.EOF
			}
			r.cur = buf
		case <-r.ctx.Done():
			return 0, r.ctx.Err()
		}
	}
	n := copy(p, r.cur.remaining())
	r.cur.off += n
	return n, nil
}

func (r *telegramRangeReader) Close() error {
	r.closeOnce.Do(func() { r.cancel() })
	select {
	case <-r.done:
	case <-r.ctx.Done():
	}
	return nil
}

func (r *telegramRangeReader) finish(err error) {
	r.finishOnce.Do(func() {
		r.mu.Lock()
		r.readErr = err
		r.mu.Unlock()
		close(r.buffers)
		close(r.done)
	})
}

func (r *telegramRangeReader) fill(ctx context.Context, api *tg.Client, location *tg.InputDocumentFileLocation, offset, remaining int64, refresh func(context.Context) (*tg.InputDocumentFileLocation, error)) error {
	dcID, _ := targetDC(ctx)
	var refreshWithDC func(context.Context) (*tg.InputDocumentFileLocation, int, error)
	if refresh != nil {
		refreshWithDC = func(refreshCtx context.Context) (*tg.InputDocumentFileLocation, int, error) {
			refreshed, err := refresh(refreshCtx)
			return refreshed, dcID, err
		}
	}
	return r.fillTargets(ctx, []*rangeDownloadTarget{{
		api:      api,
		dcID:     dcID,
		location: location,
		refresh:  refreshWithDC,
	}}, offset, remaining)
}

func (r *telegramRangeReader) fillTargets(ctx context.Context, targets []*rangeDownloadTarget, offset, remaining int64) error {
	if len(targets) == 0 {
		return ErrClientUnavailable
	}
	type readResult struct {
		seq     int64
		payload []byte
		err     error
	}

	type inFlightChunk struct {
		plan   telegramReadPlan
		ctx    context.Context
		cancel context.CancelFunc
		hedged bool
		count  int
	}

	reorderWindow := r.parallel
	if r.parallel > 1 {
		reorderWindow = max(r.parallel, min(cap(r.buffers), r.parallel*2))
	}
	fetchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	completed := make(chan readResult, reorderWindow*2)

	nextOffset, nextRemaining := offset, remaining
	var nextSeq int64
	var emitSeq int64
	inFlight := make(map[int64]*inFlightChunk, reorderWindow)
	active := 0

	startFetch := func(chunkCtx context.Context, seq int64, plan telegramReadPlan, baseIdx int) {
		active++
		go func() {
			result := readResult{seq: seq}

			var response tg.UploadFileClass
			var err error
			for attempt := range r.attempts {
				target := targets[(baseIdx+attempt)%len(targets)]
				target.locationMu.RLock()
				usedLocation := target.location
				usedDC := target.dcID
				target.locationMu.RUnlock()

				download := func(callCtx context.Context, loc *tg.InputDocumentFileLocation, dc int) (tg.UploadFileClass, error) {
					callCtx = WithTargetDC(callCtx, dc)
					if len(targets) > 1 {
						callCtx = withSkipRetryMiddleware(callCtx)
					}
					return target.api.UploadGetFile(callCtx, &tg.UploadGetFileRequest{
						Location: loc,
						Offset:   plan.offset,
						Limit:    plan.limit,
						Precise:  true,
					})
				}

				attemptCtx, attemptCancel := context.WithTimeout(chunkCtx, r.timeout)
				startedAt := time.Now()
				response, err = download(attemptCtx, usedLocation, usedDC)
				if _, expired := tgerr.AsType(err, "FILE_REFERENCE_EXPIRED"); expired && target.refresh != nil {
					target.refreshMu.Lock()
					target.locationMu.RLock()
					latestLocation := target.location
					latestDC := target.dcID
					target.locationMu.RUnlock()
					if latestLocation == usedLocation {
						refreshed, refreshedDC, refreshErr := target.refresh(attemptCtx)
						if refreshErr != nil {
							err = refreshErr
						} else {
							target.locationMu.Lock()
							target.location = refreshed
							if refreshedDC > 0 {
								target.dcID = refreshedDC
								latestDC = refreshedDC
							}
							target.locationMu.Unlock()
							latestLocation = refreshed
						}
					}
					target.refreshMu.Unlock()
					if latestLocation != nil && latestLocation != usedLocation {
						usedLocation = latestLocation
						startedAt = time.Now()
						response, err = download(attemptCtx, latestLocation, latestDC)
					}
				}
				attemptCancel()
				if target.report != nil && chunkCtx.Err() == nil {
					target.report(time.Since(startedAt), err)
				}
				if err == nil {
					break
				}
				if chunkCtx.Err() != nil {
					err = chunkCtx.Err()
					break
				}
				// gotd reports a connection drop after Telegram's ack as context.Canceled.
				// upload.getFile is safe to retry.
				if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) && !isTransientTelegramError(err) && !(len(targets) > 1 && tgerr.IsCode(err, 420)) {
					break
				}
			}

			if err != nil {
				result.err = fmt.Errorf("download Telegram document chunk at %d: %w", plan.offset, err)
			} else if file, ok := response.(*tg.UploadFile); !ok {
				result.err = fmt.Errorf("unexpected Telegram download response %T", response)
			} else if end := plan.skip + plan.length; len(file.Bytes) < end {
				result.err = io.ErrUnexpectedEOF
			} else {
				result.payload = file.Bytes[plan.skip:end]
			}
			select {
			case completed <- result:
			case <-fetchCtx.Done():
			}
		}()
	}

	launchNext := func() bool {
		if nextRemaining <= 0 || nextSeq-emitSeq >= int64(reorderWindow) {
			return false
		}
		plan := planTelegramReads(nextOffset, nextRemaining, 1)[0]
		seq := nextSeq
		nextSeq++
		nextOffset += int64(plan.length)
		nextRemaining -= int64(plan.length)

		chunkCtx, chunkCancel := context.WithCancel(fetchCtx)
		inFlight[seq] = &inFlightChunk{
			plan:   plan,
			ctx:    chunkCtx,
			cancel: chunkCancel,
			count:  1,
		}
		startFetch(chunkCtx, seq, plan, int(seq%int64(len(targets))))
		return true
	}

	for active < r.parallel && launchNext() {
	}

	ready := make(map[int64][]byte, reorderWindow)
	var hedgeTimer *time.Timer
	var hedgeC <-chan time.Time
	stopHedge := func() {
		if hedgeTimer != nil {
			if !hedgeTimer.Stop() {
				select {
				case <-hedgeTimer.C:
				default:
				}
			}
			hedgeTimer = nil
			hedgeC = nil
		}
	}
	defer stopHedge()

	armHedgeIfNeeded := func() {
		if r.hedgeDelay <= 0 || hedgeTimer != nil || len(ready) == 0 {
			return
		}
		flight := inFlight[emitSeq]
		if flight == nil || flight.hedged {
			return
		}
		hedgeTimer = time.NewTimer(r.hedgeDelay)
		hedgeC = hedgeTimer.C
	}

	for len(inFlight) > 0 || len(ready) > 0 {
		armHedgeIfNeeded()
		select {
		case <-hedgeC:
			hedgeTimer = nil
			hedgeC = nil
			if flight := inFlight[emitSeq]; flight != nil && !flight.hedged {
				flight.hedged = true
				flight.count++
				startFetch(flight.ctx, emitSeq, flight.plan, int((emitSeq+1)%int64(len(targets))))
			}
		case result := <-completed:
			active--
			flight := inFlight[result.seq]
			if flight == nil {
				continue
			}
			flight.count--
			if result.err != nil {
				if flight.count == 0 {
					flight.cancel()
					delete(inFlight, result.seq)
					return result.err
				}
				continue
			}
			flight.cancel()
			delete(inFlight, result.seq)
			ready[result.seq] = result.payload

			for {
				payload, ok := ready[emitSeq]
				if !ok {
					break
				}
				stopHedge()
				select {
				case r.buffers <- getTelegramRangeBuffer(payload):
					delete(ready, emitSeq)
					emitSeq++
				case <-ctx.Done():
					return ctx.Err()
				}
			}

			for len(inFlight) < r.parallel && launchNext() {
			}
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func planTelegramReads(offset, remaining int64, count int) []telegramReadPlan {
	plans := make([]telegramReadPlan, 0, count)
	for remaining > 0 && len(plans) < count {
		requestOffset := offset / telegramReadAlign * telegramReadAlign
		skip := int(offset - requestOffset)
		boundaryRemaining := telegramReadChunk - int(requestOffset%telegramReadChunk)
		maxLimit := telegramReadAlign
		for maxLimit*2 <= boundaryRemaining {
			maxLimit *= 2
		}
		length := int(min(remaining, int64(maxLimit-skip)))
		limit := telegramReadAlign
		for limit < skip+length {
			limit *= 2
		}
		plans = append(plans, telegramReadPlan{
			offset: requestOffset, limit: limit, skip: skip, length: length,
		})
		offset += int64(length)
		remaining -= int64(length)
	}
	return plans
}

func (b *telegramRangeBuffer) empty() bool {
	return b == nil || len(b.buf)-b.off <= 0
}

func (b *telegramRangeBuffer) remaining() []byte {
	return b.buf[b.off:]
}

func (s *GotdStorage) CopyPart(ctx context.Context, userID, sourceChannelID, sourceMessageID, destinationChannelID int64) (StoredPart, error) {
	if s.runner == nil || userID <= 0 || sourceChannelID == 0 || sourceMessageID <= 0 || destinationChannelID == 0 {
		return StoredPart{}, ErrInvalidRequest
	}
	var copied StoredPart
	err := s.runner.Run(ctx, userID, OperationManage, func(runCtx context.Context, api *tg.Client) error {
		location, size, _, err := documentLocation(runCtx, api, sourceChannelID, sourceMessageID, s.globalCache)
		if err != nil {
			return err
		}
		destination, err := cachedInputChannel(runCtx, api, destinationChannelID, s.globalCache)
		if err != nil {
			return err
		}
		var randomBytes [8]byte
		if _, err := cryptorand.Read(randomBytes[:]); err != nil {
			return fmt.Errorf("generate Telegram copy random id: %w", err)
		}
		response, err := api.MessagesSendMedia(runCtx, &tg.MessagesSendMediaRequest{
			Silent:   true,
			Peer:     &tg.InputPeerChannel{ChannelID: destination.ChannelID, AccessHash: destination.AccessHash},
			Media:    &tg.InputMediaDocument{ID: &tg.InputDocument{ID: location.ID, AccessHash: location.AccessHash, FileReference: location.FileReference}},
			RandomID: int64(binary.BigEndian.Uint64(randomBytes[:])),
		})
		if err != nil {
			return fmt.Errorf("copy Telegram document: %w", err)
		}
		messageID, copiedSize, err := uploadedMessage(response)
		if err != nil {
			return err
		}
		if copiedSize != size {
			return fmt.Errorf("%w: copied %d, source %d", ErrSizeMismatch, copiedSize, size)
		}
		copied = StoredPart{ChannelID: destinationChannelID, MessageID: messageID, Size: copiedSize}
		return nil
	})
	if err != nil {
		return StoredPart{}, err
	}
	return copied, nil
}

func (s *GotdStorage) DeleteMessages(ctx context.Context, userID, channelID int64, messageIDs []int64) error {
	if s.runner == nil || userID <= 0 || channelID == 0 {
		return ErrInvalidRequest
	}
	if len(messageIDs) == 0 {
		return nil
	}
	return s.runner.Run(ctx, userID, OperationManage, func(runCtx context.Context, api *tg.Client) error {
		channel, err := cachedInputChannel(runCtx, api, channelID, s.globalCache)
		if errors.Is(err, ErrInvalidChannel) {
			return nil
		}
		if err != nil {
			return err
		}
		for start := 0; start < len(messageIDs); start += deleteBatchSize {
			end := min(start+deleteBatchSize, len(messageIDs))
			ids := make([]int, 0, end-start)
			for _, id := range messageIDs[start:end] {
				if id <= 0 {
					return ErrInvalidRequest
				}
				ids = append(ids, int(id))
			}
			if _, err := api.ChannelsDeleteMessages(runCtx, &tg.ChannelsDeleteMessagesRequest{Channel: channel, ID: ids}); err != nil {
				if isStaleChannelAccessError(err) {
					evictInputChannel(runCtx, channelID, s.globalCache)
					refreshed, refreshErr := cachedInputChannel(runCtx, api, channelID, s.globalCache)
					if errors.Is(refreshErr, ErrInvalidChannel) {
						return nil
					}
					if refreshErr != nil {
						return refreshErr
					}
					channel = refreshed
					if _, retryErr := api.ChannelsDeleteMessages(runCtx, &tg.ChannelsDeleteMessagesRequest{Channel: channel, ID: ids}); retryErr != nil {
						if isStaleChannelAccessError(retryErr) {
							evictInputChannel(runCtx, channelID, s.globalCache)
							return nil
						}
						return fmt.Errorf("delete Telegram messages: %w", retryErr)
					}
					continue
				}
				return fmt.Errorf("delete Telegram messages: %w", err)
			}
		}
		return nil
	})
}

func (s *GotdStorage) ListDocumentMessages(ctx context.Context, request ListDocumentMessagesRequest) (DocumentMessagePage, error) {
	if s.runner == nil || request.UserID <= 0 || request.ChannelID == 0 || request.BeforeID < 0 || request.Limit <= 0 || request.Limit > 100 {
		return DocumentMessagePage{}, ErrInvalidRequest
	}
	var page DocumentMessagePage
	err := s.runner.Run(ctx, request.UserID, OperationManage, func(runCtx context.Context, api *tg.Client) error {
		channel, err := cachedInputChannel(runCtx, api, request.ChannelID, s.globalCache)
		if err != nil {
			return err
		}
		result, err := api.MessagesGetHistory(runCtx, &tg.MessagesGetHistoryRequest{
			Peer:     &tg.InputPeerChannel{ChannelID: channel.ChannelID, AccessHash: channel.AccessHash},
			OffsetID: int(request.BeforeID), Limit: request.Limit,
		})
		if err != nil && isStaleChannelAccessError(err) {
			evictInputChannel(runCtx, request.ChannelID, s.globalCache)
			refreshed, refreshErr := cachedInputChannel(runCtx, api, request.ChannelID, s.globalCache)
			if refreshErr != nil {
				return refreshErr
			}
			result, err = api.MessagesGetHistory(runCtx, &tg.MessagesGetHistoryRequest{
				Peer:     &tg.InputPeerChannel{ChannelID: refreshed.ChannelID, AccessHash: refreshed.AccessHash},
				OffsetID: int(request.BeforeID), Limit: request.Limit,
			})
			if err != nil && isStaleChannelAccessError(err) {
				evictInputChannel(runCtx, request.ChannelID, s.globalCache)
				return fmt.Errorf("list Telegram channel history: %w: %w", ErrInvalidChannel, err)
			}
		}
		if err != nil {
			return fmt.Errorf("list Telegram channel history: %w", err)
		}
		modified, ok := result.AsModified()
		if !ok {
			return errors.New("list Telegram channel history: unexpected unmodified response")
		}
		messages := modified.GetMessages()
		page.Exhausted = len(messages) < request.Limit
		for _, item := range messages {
			message, ok := item.(*tg.Message)
			if !ok {
				continue
			}
			if page.BeforeID == 0 || int64(message.ID) < page.BeforeID {
				page.BeforeID = int64(message.ID)
			}
			if _, ok := message.Media.(*tg.MessageMediaDocument); ok {
				page.Messages = append(page.Messages, DocumentMessage{ID: int64(message.ID), CreatedAt: time.Unix(int64(message.Date), 0).UTC()})
			}
		}
		if len(messages) > 0 && page.BeforeID == 0 {
			return errors.New("list Telegram channel history: page has no usable message ID")
		}
		return nil
	})
	if err != nil {
		return DocumentMessagePage{}, err
	}
	return page, nil
}

func (s *GotdStorage) CreateChannel(ctx context.Context, userID int64, name string) (Channel, error) {
	if s.runner == nil || userID <= 0 || strings.TrimSpace(name) == "" {
		return Channel{}, ErrInvalidRequest
	}
	var created Channel
	err := s.runner.Run(ctx, userID, OperationManage, func(runCtx context.Context, api *tg.Client) error {
		response, err := api.ChannelsCreateChannel(runCtx, &tg.ChannelsCreateChannelRequest{
			Title:     strings.TrimSpace(name),
			Broadcast: true,
		})
		if err != nil {
			return fmt.Errorf("create Telegram channel: %w", err)
		}
		updates, ok := response.(*tg.Updates)
		if !ok {
			return fmt.Errorf("unexpected Telegram channel response %T", response)
		}
		for _, chat := range updates.Chats {
			channel, ok := chat.(*tg.Channel)
			if !ok || !isBroadcastChannel(channel) {
				continue
			}
			if s.botProvider != nil {
				bots, botErr := s.botProvider.ChannelBots(runCtx, userID, api)
				if botErr != nil {
					_, _ = api.ChannelsDeleteChannel(runCtx, channel.AsInput())
					return fmt.Errorf("resolve Telegram upload bots: %w", botErr)
				}
				for _, bot := range bots {
					if adminErr := setBotAdmin(runCtx, api, channel.AsInput(), bot); adminErr != nil {
						_, _ = api.ChannelsDeleteChannel(runCtx, channel.AsInput())
						return fmt.Errorf("add Telegram upload bot as channel admin: %w", adminErr)
					}
				}
			}
			created = Channel{ID: channel.ID, Name: channel.Title}
			return nil
		}
		return ErrInvalidChannel
	})
	if err != nil {
		return Channel{}, err
	}
	return created, nil
}

func (s *GotdStorage) DeleteChannel(ctx context.Context, userID, channelID int64) error {
	if s.runner == nil || userID <= 0 || channelID == 0 {
		return ErrInvalidRequest
	}
	return s.runner.Run(ctx, userID, OperationManage, func(runCtx context.Context, api *tg.Client) error {
		defer evictInputChannel(runCtx, channelID, s.globalCache)
		channel, err := fullChannel(runCtx, api, channelID)
		if errors.Is(err, ErrInvalidChannel) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := api.ChannelsDeleteChannel(runCtx, channel.AsInput()); err != nil {
			if isStaleChannelAccessError(err) {
				return nil
			}
			return fmt.Errorf("delete Telegram channel: %w", err)
		}
		return nil
	})
}

func (s *GotdStorage) InviteBot(ctx context.Context, userID, channelID int64, username string) error {
	username = strings.TrimPrefix(strings.TrimSpace(username), "@")
	if s.runner == nil || userID <= 0 || channelID == 0 || username == "" {
		return ErrInvalidRequest
	}
	return s.runner.Run(ctx, userID, OperationManage, func(runCtx context.Context, api *tg.Client) error {
		slog.InfoContext(runCtx, "Resolving Telegram channel for bot provisioning",
			"user_id", userID,
			"channel_id", channelID,
			"bot_username", username,
		)
		channel, err := fullChannel(runCtx, api, channelID)
		if err != nil {
			return err
		}
		if !isBroadcastChannel(channel) {
			slog.InfoContext(runCtx, "Skipping bot provisioning for non-broadcast chat", "user_id", userID, "channel_id", channelID)
			return nil
		}
		resolved, err := api.ContactsResolveUsername(runCtx, &tg.ContactsResolveUsernameRequest{Username: username})
		if err != nil {
			return fmt.Errorf("resolve Telegram bot %s: %w", username, err)
		}
		var bot tg.InputUserClass
		var botID int64
		for _, item := range resolved.Users {
			user, ok := item.(*tg.User)
			if ok && user.Bot && strings.EqualFold(user.Username, username) {
				bot = user.AsInput()
				botID = user.ID
				break
			}
		}
		if bot == nil {
			return fmt.Errorf("resolve Telegram bot %s: %w", username, ErrInvalidRequest)
		}
		slog.InfoContext(runCtx, "Promoting Telegram bot to channel admin",
			"user_id", userID,
			"channel_id", channelID,
			"bot_id", botID,
			"bot_username", username,
		)
		if err := setBotAdmin(runCtx, api, channel.AsInput(), bot); err != nil {
			if isStaleChannelAccessError(err) {
				evictInputChannel(runCtx, channelID, s.globalCache)
				return fmt.Errorf("add Telegram bot %s as admin in channel %d: %w: %w", username, channelID, ErrInvalidChannel, err)
			}
			return fmt.Errorf("add Telegram bot %s as admin in channel %d: %w", username, channelID, err)
		}
		slog.InfoContext(runCtx, "Telegram bot promoted to channel admin",
			"user_id", userID,
			"channel_id", channelID,
			"bot_id", botID,
			"bot_username", username,
		)
		return nil
	})
}

func setBotAdmin(ctx context.Context, api *tg.Client, channel tg.InputChannelClass, bot tg.InputUserClass) error {
	if api == nil || channel == nil || bot == nil {
		return ErrInvalidRequest
	}

	required := tg.ChatAdminRights{
		ChangeInfo:     true,
		PostMessages:   true,
		EditMessages:   true,
		DeleteMessages: true,
		BanUsers:       true,
		InviteUsers:    true,
		PinMessages:    true,
		ManageCall:     true,
		Other:          true,
		ManageTopics:   true,
	}

	_, err := api.ChannelsEditAdmin(ctx, &tg.ChannelsEditAdminRequest{
		Channel:     channel,
		UserID:      bot,
		AdminRights: required,
		Rank:        "bot",
	})
	return err
}

const channelAccessHashCacheTTL = 24 * time.Hour

func cachedInputChannel(ctx context.Context, api *tg.Client, channelID int64, c cache.Cacher) (*tg.InputChannel, error) {
	clientID, ok := ClientID(ctx)
	if c == nil || !ok {
		return inputChannel(ctx, api, channelID)
	}
	gk := cache.Key("telegram", "channel", clientID, channelID)
	accessHash, err := cache.Fetch(ctx, c, gk, channelAccessHashCacheTTL, func() (int64, error) {
		channel, err := inputChannel(ctx, api, channelID)
		if err != nil {
			return 0, err
		}
		return channel.AccessHash, nil
	})
	if err != nil {
		return nil, err
	}
	return &tg.InputChannel{ChannelID: channelID, AccessHash: accessHash}, nil
}

func evictInputChannel(ctx context.Context, channelID int64, c cache.Cacher) {
	clientID, ok := ClientID(ctx)
	if c == nil || !ok {
		return
	}
	_ = c.Delete(ctx, cache.Key("telegram", "channel", clientID, channelID))
}

func isStaleChannelAccessError(err error) bool {
	return tgerr.Is(err, "CHANNEL_INVALID", "CHANNEL_PRIVATE")
}

func inputChannel(ctx context.Context, api *tg.Client, channelID int64) (*tg.InputChannel, error) {
	channel, err := fullChannel(ctx, api, channelID)
	if err != nil {
		return nil, err
	}
	return channel.AsInput(), nil
}

func fullChannel(ctx context.Context, api *tg.Client, channelID int64) (*tg.Channel, error) {
	response, err := api.ChannelsGetChannels(ctx, []tg.InputChannelClass{&tg.InputChannel{ChannelID: channelID}})
	if err != nil {
		if isStaleChannelAccessError(err) {
			return nil, fmt.Errorf("resolve Telegram channel: %w: %w", ErrInvalidChannel, err)
		}
		return nil, fmt.Errorf("resolve Telegram channel: %w", err)
	}
	chats := response.GetChats()
	if len(chats) == 0 {
		return nil, ErrInvalidChannel
	}
	channel, ok := chats[0].(*tg.Channel)
	if !ok {
		return nil, fmt.Errorf("unexpected Telegram chat %T", chats[0])
	}
	return channel, nil
}

func uploadedMessage(response tg.UpdatesClass) (int64, int64, error) {
	updates, ok := response.(*tg.Updates)
	if !ok {
		return 0, 0, fmt.Errorf("unexpected Telegram upload response %T", response)
	}
	for _, update := range updates.Updates {
		channelMessage, ok := update.(*tg.UpdateNewChannelMessage)
		if !ok {
			continue
		}
		msg, ok := channelMessage.Message.(*tg.Message)
		if !ok {
			continue
		}
		document, ok := messageDocument(msg)
		if !ok {
			return 0, 0, ErrDocumentNotFound
		}
		return int64(msg.ID), document.Size, nil
	}
	return 0, 0, ErrMessageNotFound
}

func documentLocation(ctx context.Context, api *tg.Client, channelID, messageID int64, c cache.Cacher) (*tg.InputDocumentFileLocation, int64, int, error) {
	channel, err := cachedInputChannel(ctx, api, channelID, c)
	if err != nil {
		return nil, 0, 0, err
	}
	response, err := api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: channel,
		ID:      []tg.InputMessageClass{&tg.InputMessageID{ID: int(messageID)}},
	})
	if err != nil {
		return nil, 0, 0, fmt.Errorf("get Telegram document message: %w", err)
	}
	modified, ok := response.AsModified()
	if !ok || len(modified.GetMessages()) == 0 {
		return nil, 0, 0, ErrMessageNotFound
	}
	msg, ok := modified.GetMessages()[0].(*tg.Message)
	if !ok {
		return nil, 0, 0, ErrMessageNotFound
	}
	document, ok := messageDocument(msg)
	if !ok {
		return nil, 0, 0, ErrDocumentNotFound
	}
	return document.AsInputDocumentFileLocation(""), document.Size, document.DCID, nil
}

func batchDocumentSizes(ctx context.Context, api *tg.Client, channelID int64, messageIDs []int64, c cache.Cacher) (map[int64]int64, error) {
	if len(messageIDs) == 0 {
		return map[int64]int64{}, nil
	}
	channel, err := cachedInputChannel(ctx, api, channelID, c)
	if err != nil {
		return nil, err
	}
	inputIDs := make([]tg.InputMessageClass, len(messageIDs))
	for i, id := range messageIDs {
		inputIDs[i] = &tg.InputMessageID{ID: int(id)}
	}
	response, err := api.ChannelsGetMessages(ctx, &tg.ChannelsGetMessagesRequest{
		Channel: channel,
		ID:      inputIDs,
	})
	if err != nil {
		return nil, fmt.Errorf("get Telegram messages: %w", err)
	}
	modified, ok := response.AsModified()
	if !ok {
		return nil, ErrMessageNotFound
	}
	clientID, hasClientID := ClientID(ctx)
	sizes := make(map[int64]int64, len(modified.GetMessages()))
	for _, m := range modified.GetMessages() {
		msg, ok := m.(*tg.Message)
		if !ok {
			continue
		}
		document, ok := messageDocument(msg)
		if !ok {
			continue
		}
		sizes[int64(msg.ID)] = document.Size
		if c != nil && hasClientID {
			gk := cache.Key("telegram", "document", clientID, channelID, int64(msg.ID))
			_ = c.Set(ctx, gk, cachedDocumentLocation{
				Location: document.AsInputDocumentFileLocation(""),
				Size:     document.Size,
				DCID:     document.DCID,
			}, 4*time.Hour)
		}
	}
	return sizes, nil
}

func messageDocument(msg *tg.Message) (*tg.Document, bool) {
	media, ok := msg.Media.(*tg.MessageMediaDocument)
	if !ok {
		return nil, false
	}
	document, ok := media.Document.(*tg.Document)
	return document, ok
}

type cancelReadCloser struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (r *cancelReadCloser) Close() error {
	r.cancel()
	return r.ReadCloser.Close()
}
