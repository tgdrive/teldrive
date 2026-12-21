package transfer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/tgdrive/teldrive/v2/internal/cache"
	"github.com/tgdrive/teldrive/v2/internal/contentcrypto"
	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/telegramstore"
	"github.com/tgdrive/varc/source"
)

type countingRangeStorage struct {
	data          map[int64][]byte
	openCalls     atomic.Int32
	prefetchCalls atomic.Int32
	prefetchedIDs []int64
	mu            sync.Mutex
}

func (s *countingRangeStorage) OpenRange(_ context.Context, req telegramstore.RangeRequest) (io.ReadCloser, error) {
	s.openCalls.Add(1)
	raw, ok := s.data[req.MessageID]
	if !ok {
		return nil, telegramstore.ErrDocumentNotFound
	}
	if req.Offset > int64(len(raw)) {
		return io.NopCloser(bytes.NewReader(nil)), nil
	}
	end := int64(len(raw))
	if req.Length >= 0 && req.Offset+req.Length < end {
		end = req.Offset + req.Length
	}
	return io.NopCloser(bytes.NewReader(raw[req.Offset:end])), nil
}

func (s *countingRangeStorage) Metadata(_ context.Context, req telegramstore.MetadataRequest) (telegramstore.StoredPart, error) {
	return telegramstore.StoredPart{ChannelID: req.ChannelID, MessageID: req.MessageID, Size: int64(len(s.data[req.MessageID]))}, nil
}

func (s *countingRangeStorage) OpenDownloadSession(_ context.Context, _ int64) (telegramstore.DownloadSession, error) {
	return &countingPrefetchSession{storage: s}, nil
}

func (s *countingRangeStorage) Upload(context.Context, telegramstore.UploadRequest) (telegramstore.StoredPart, error) {
	return telegramstore.StoredPart{}, nil
}
func (s *countingRangeStorage) DeleteMessages(context.Context, int64, int64, []int64) error {
	return nil
}
func (s *countingRangeStorage) CopyPart(context.Context, int64, int64, int64, int64) (telegramstore.StoredPart, error) {
	return telegramstore.StoredPart{}, nil
}
func (s *countingRangeStorage) CreateChannel(context.Context, int64, string) (telegramstore.Channel, error) {
	return telegramstore.Channel{}, nil
}
func (s *countingRangeStorage) DeleteChannel(context.Context, int64, int64) error { return nil }

type countingPrefetchSession struct {
	storage *countingRangeStorage
}

func (s *countingPrefetchSession) Metadata(ctx context.Context, req telegramstore.MetadataRequest) (telegramstore.StoredPart, error) {
	return s.storage.Metadata(ctx, req)
}

func (s *countingPrefetchSession) OpenRange(ctx context.Context, req telegramstore.RangeRequest) (io.ReadCloser, error) {
	return s.storage.OpenRange(ctx, req)
}

func (s *countingPrefetchSession) PrefetchPart(_ context.Context, _ int64, messageID int64) {
	s.storage.prefetchCalls.Add(1)
	s.storage.mu.Lock()
	s.storage.prefetchedIDs = append(s.storage.prefetchedIDs, messageID)
	s.storage.mu.Unlock()
}

func (s *countingPrefetchSession) Close() error { return nil }

func TestDownloadReaderNonDestructiveSmallForwardSeek(t *testing.T) {
	t.Parallel()
	fileID := uuid.New()
	partData := make([]byte, 512*1024)
	for i := range partData {
		partData[i] = byte(i % 251)
	}
	catalog := &downloadCatalog{
		file: &sqlcgen.File{
			ID:     pgtype.UUID{Bytes: fileID, Valid: true},
			UserID: 7, Name: "movie.mkv", Kind: sqlcgen.FileKindFile,
			Size: pgtype.Int8{Int64: int64(len(partData)), Valid: true}, Status: sqlcgen.FileStatusActive,
		},
		parts: []*sqlcgen.FilePart{
			{PartNo: 1, ChannelID: 11, MessageID: 201, PlainSize: pgtype.Int8{Int64: int64(len(partData)), Valid: true}, StoredSize: pgtype.Int8{Int64: int64(len(partData)), Valid: true}},
		},
	}
	storage := &countingRangeStorage{data: map[int64][]byte{201: partData}}
	dl, err := NewDownloader(catalog, storage, nil).Open(context.Background(), DownloadRequest{
		UserID: 7, FileID: fileID, Offset: 0, Length: -1,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer dl.Reader.Close()

	// Read first 64 bytes -> opens Telegram stream once.
	buf := make([]byte, 64)
	if _, err := io.ReadFull(dl.Reader, buf); err != nil {
		t.Fatalf("first read: %v", err)
	}
	if !bytes.Equal(buf, partData[:64]) {
		t.Fatal("first read mismatch")
	}
	if got := storage.openCalls.Load(); got != 1 {
		t.Fatalf("openCalls after first read = %d, want 1", got)
	}

	// Small forward seek (32 KiB <= 256 KiB): must NOT reopen Telegram stream!
	if pos, err := dl.Reader.Seek(32*1024, io.SeekCurrent); err != nil || pos != 64+32*1024 {
		t.Fatalf("small forward Seek = (%d, %v)", pos, err)
	}
	if _, err := io.ReadFull(dl.Reader, buf); err != nil {
		t.Fatalf("read after small forward seek: %v", err)
	}
	if !bytes.Equal(buf, partData[64+32*1024:128+32*1024]) {
		t.Fatal("data mismatch after small forward seek")
	}
	if got := storage.openCalls.Load(); got != 1 {
		t.Fatalf("openCalls after small forward seek = %d, want 1 (stream reused)", got)
	}

	// Large forward seek (> 256 KiB): must reopen Telegram stream at the new offset.
	target := int64(400 * 1024)
	if pos, err := dl.Reader.Seek(target, io.SeekStart); err != nil || pos != target {
		t.Fatalf("large forward Seek = (%d, %v)", pos, err)
	}
	if _, err := io.ReadFull(dl.Reader, buf); err != nil {
		t.Fatalf("read after large forward seek: %v", err)
	}
	if !bytes.Equal(buf, partData[target:target+64]) {
		t.Fatal("data mismatch after large forward seek")
	}
	if got := storage.openCalls.Load(); got != 2 {
		t.Fatalf("openCalls after large forward seek = %d, want 2", got)
	}

	// Backward seek: must reopen cleanly.
	if pos, err := dl.Reader.Seek(10, io.SeekStart); err != nil || pos != 10 {
		t.Fatalf("backward Seek = (%d, %v)", pos, err)
	}
	if _, err := io.ReadFull(dl.Reader, buf); err != nil {
		t.Fatalf("read after backward seek: %v", err)
	}
	if !bytes.Equal(buf, partData[10:74]) {
		t.Fatal("data mismatch after backward seek")
	}
	if got := storage.openCalls.Load(); got != 3 {
		t.Fatalf("openCalls after backward seek = %d, want 3", got)
	}
}

func TestDownloaderEncryptedPartNonceCacheSkipsHeaderRead(t *testing.T) {
	t.Parallel()
	const key = "test-encryption-key"
	const salt = "part-salt-1"
	cipher, err := contentcrypto.NewCipher(key, salt)
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}
	plaintext := make([]byte, 160*1024)
	for i := range plaintext {
		plaintext[i] = byte((i*13 + 5) % 251)
	}
	encReader, err := cipher.EncryptData(bytes.NewReader(plaintext))
	if err != nil {
		t.Fatalf("EncryptData: %v", err)
	}
	ciphertext, err := io.ReadAll(encReader)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}

	fileID := uuid.New()
	catalog := &downloadCatalog{
		file: &sqlcgen.File{
			ID: pgtype.UUID{Bytes: fileID, Valid: true}, UserID: 7, Name: "enc.bin", Kind: sqlcgen.FileKindFile,
			Size: pgtype.Int8{Int64: int64(len(plaintext)), Valid: true}, Encryption: true, EncryptionKeyVersion: pgtype.Int4{Int32: 1, Valid: true}, Status: sqlcgen.FileStatusActive,
		},
		parts: []*sqlcgen.FilePart{{
			PartNo: 1, ChannelID: 11, MessageID: 301,
			PlainSize:  pgtype.Int8{Int64: int64(len(plaintext)), Valid: true},
			StoredSize: pgtype.Int8{Int64: int64(len(ciphertext)), Valid: true},
			Salt:       pgtype.Text{String: salt, Valid: true},
		}},
	}
	storage := &countingRangeStorage{data: map[int64][]byte{301: ciphertext}}
	globalCache := cache.NewMemoryCache(64 * 1024)
	defer globalCache.Close()
	downloader := NewDownloader(catalog, storage, staticKeyProvider(key)).WithGlobalCache(globalCache)

	// First ranged read at offset > 0: reads header + data (2 OpenRange calls) and caches nonce.
	dl1, err := downloader.Open(context.Background(), DownloadRequest{
		UserID: 7, FileID: fileID, Offset: 70 * 1024, Length: 4096,
	})
	if err != nil {
		t.Fatalf("Open 1: %v", err)
	}
	got1, err := io.ReadAll(dl1.Reader)
	_ = dl1.Reader.Close()
	if err != nil {
		t.Fatalf("ReadAll 1: %v", err)
	}
	if !bytes.Equal(got1, plaintext[70*1024:70*1024+4096]) {
		t.Fatal("first encrypted range mismatch")
	}
	if storage.openCalls.Load() != 2 {
		t.Fatalf("first ranged openCalls = %d, want 2", storage.openCalls.Load())
	}

	// Second ranged read at offset > 0 on same Downloader: must make ONLY 1 OpenRange call!
	storage.openCalls.Store(0)
	dl2, err := downloader.Open(context.Background(), DownloadRequest{
		UserID: 7, FileID: fileID, Offset: 130 * 1024, Length: 4096,
	})
	if err != nil {
		t.Fatalf("Open 2: %v", err)
	}
	got2, err := io.ReadAll(dl2.Reader)
	_ = dl2.Reader.Close()
	if err != nil {
		t.Fatalf("ReadAll 2: %v", err)
	}
	if !bytes.Equal(got2, plaintext[130*1024:130*1024+4096]) {
		t.Fatal("second encrypted range mismatch")
	}
	if storage.openCalls.Load() != 1 {
		t.Fatalf("cached ranged openCalls = %d, want 1 (header RPC skipped)", storage.openCalls.Load())
	}
}

type staticKeyProvider string

func (k staticKeyProvider) Key(context.Context, int64, int32) (string, error) {
	return string(k), nil
}

func TestDownloadReaderPrefetchesNextPartOnMultiPartRead(t *testing.T) {
	t.Parallel()
	fileID := uuid.New()
	catalog := &downloadCatalog{
		file: &sqlcgen.File{
			ID: pgtype.UUID{Bytes: fileID, Valid: true}, UserID: 7, Name: "multi.bin", Kind: sqlcgen.FileKindFile,
			Size: pgtype.Int8{Int64: 12, Valid: true}, Status: sqlcgen.FileStatusActive,
		},
		parts: []*sqlcgen.FilePart{
			{PartNo: 1, ChannelID: 11, MessageID: 401, PlainSize: pgtype.Int8{Int64: 6, Valid: true}, StoredSize: pgtype.Int8{Int64: 6, Valid: true}},
			{PartNo: 2, ChannelID: 11, MessageID: 402, PlainSize: pgtype.Int8{Int64: 6, Valid: true}, StoredSize: pgtype.Int8{Int64: 6, Valid: true}},
		},
	}
	storage := &countingRangeStorage{data: map[int64][]byte{
		401: []byte("abcdef"),
		402: []byte("ghijkl"),
	}}
	dl, err := NewDownloader(catalog, storage, nil).Open(context.Background(), DownloadRequest{
		UserID: 7, FileID: fileID, Offset: 0, Length: -1,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer dl.Reader.Close()

	// Read 2 bytes from part 1 -> should trigger prefetch of part 2 (MessageID 402) once.
	buf := make([]byte, 2)
	if _, err := io.ReadFull(dl.Reader, buf); err != nil {
		t.Fatalf("Read 1: %v", err)
	}
	if _, err := io.ReadFull(dl.Reader, buf); err != nil {
		t.Fatalf("Read 2: %v", err)
	}
	if storage.prefetchCalls.Load() != 1 {
		t.Fatalf("prefetchCalls = %d, want 1", storage.prefetchCalls.Load())
	}
	storage.mu.Lock()
	ids := append([]int64(nil), storage.prefetchedIDs...)
	storage.mu.Unlock()
	if len(ids) != 1 || ids[0] != 402 {
		t.Fatalf("prefetchedIDs = %v, want [402]", ids)
	}
}

type countingCatalog struct {
	mu             sync.Mutex
	file           *sqlcgen.File
	parts          []*sqlcgen.FilePart
	getCalls       int
	listPartsCalls int
}

func (c *countingCatalog) Get(_ context.Context, _ int64, _ uuid.UUID) (*sqlcgen.File, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.getCalls++
	cp := *c.file
	return &cp, nil
}

func (c *countingCatalog) Parts(_ context.Context, _ int64, _ uuid.UUID) ([]*sqlcgen.FilePart, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.listPartsCalls++
	return c.parts, nil
}

func (c *countingCatalog) UpdatePartSizes(_ context.Context, _ uuid.UUID, _ int32, _, _ int64) error {
	return nil
}

func TestDownloadCacheObjectReusesPartsAndDetectsGenerationChange(t *testing.T) {
	t.Parallel()
	fileID := uuid.New()
	cat := &countingCatalog{
		file: &sqlcgen.File{
			ID: pgtype.UUID{Bytes: fileID, Valid: true}, UserID: 7, Name: "cached.bin", Kind: sqlcgen.FileKindFile,
			Size: pgtype.Int8{Int64: 16, Valid: true}, Generation: 1, Status: sqlcgen.FileStatusActive,
		},
		parts: []*sqlcgen.FilePart{
			{PartNo: 1, ChannelID: 11, MessageID: 501, PlainSize: pgtype.Int8{Int64: 16, Valid: true}, StoredSize: pgtype.Int8{Int64: 16, Valid: true}},
		},
	}
	storage := &countingRangeStorage{data: map[int64][]byte{501: []byte("0123456789abcdef")}}
	downloader := NewDownloader(cat, storage, nil)

	obj := &downloadCacheObject{
		downloader: downloader,
		request:    DownloadRequest{UserID: 7, FileID: fileID},
		version:    downloadCacheVersion(cat.file),
		meta:       source.Metadata{Size: 16},
	}

	// First two chunk reads: Parts should be called only ONCE and reused on the second chunk.
	rc1, err := obj.OpenRange(context.Background(), 0, 8)
	if err != nil {
		t.Fatalf("OpenRange 1: %v", err)
	}
	b1, _ := io.ReadAll(rc1)
	_ = rc1.Close()
	if string(b1) != "01234567" {
		t.Fatalf("chunk 1 = %q, want 01234567", b1)
	}

	rc2, err := obj.OpenRange(context.Background(), 8, 16)
	if err != nil {
		t.Fatalf("OpenRange 2: %v", err)
	}
	b2, _ := io.ReadAll(rc2)
	_ = rc2.Close()
	if string(b2) != "89abcdef" {
		t.Fatalf("chunk 2 = %q, want 89abcdef", b2)
	}

	cat.mu.Lock()
	listCalls := cat.listPartsCalls
	getCalls := cat.getCalls
	cat.file.Generation = 2
	cat.mu.Unlock()

	if listCalls != 1 {
		t.Fatalf("ListParts calls = %d, want 1 (reused across chunk misses)", listCalls)
	}
	if getCalls != 2 {
		t.Fatalf("Get calls = %d, want 2 (generation verified per chunk)", getCalls)
	}

	// After generation bump, OpenRange must reject with source.ErrObjectChanged.
	if _, err := obj.OpenRange(context.Background(), 0, 8); !errors.Is(err, source.ErrObjectChanged) {
		t.Fatalf("OpenRange after generation bump error = %v, want source.ErrObjectChanged", err)
	}
}
