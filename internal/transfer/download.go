package transfer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/google/uuid"
	varccache "github.com/tgdrive/varc/cache"

	"github.com/tgdrive/teldrive/v2/internal/contentcrypto"
	"github.com/tgdrive/teldrive/v2/internal/db/sqlcgen"
	"github.com/tgdrive/teldrive/v2/internal/telegramstore"
)

var (
	ErrInvalidDownload       = errors.New("invalid download request")
	ErrRangeNotSatisfiable   = errors.New("download range is not satisfiable")
	ErrCorruptPartLayout     = errors.New("file part layout is inconsistent")
	ErrDownloadNotConfigured = errors.New("download pipeline is not configured")
)

// FileCatalog is the finalized catalog boundary required by Downloader.
type FileCatalog interface {
	Get(context.Context, int64, uuid.UUID) (*sqlcgen.File, error)
	Parts(context.Context, int64, uuid.UUID) ([]*sqlcgen.FilePart, error)
}

type PartSizeBackfiller interface {
	UpdatePartSizes(context.Context, uuid.UUID, int32, int64, int64) error
}

type PartSizeBatchBackfiller interface {
	UpdatePartSizesMany(context.Context, uuid.UUID, map[int32][2]int64) error
}

const (
	maxPartNonceCacheEntries = 4096
	maxDiscardForwardSeek    = 256 << 10
)

type partNonceKey struct {
	channelID int64
	messageID int64
}

type partNonceCache struct {
	mu      sync.RWMutex
	entries map[partNonceKey][24]byte
	order   []partNonceKey
}

func newPartNonceCache() *partNonceCache {
	return &partNonceCache{
		entries: make(map[partNonceKey][24]byte),
	}
}

func (c *partNonceCache) get(channelID, messageID int64) ([24]byte, bool) {
	if c == nil {
		return [24]byte{}, false
	}
	c.mu.RLock()
	v, ok := c.entries[partNonceKey{channelID: channelID, messageID: messageID}]
	c.mu.RUnlock()
	return v, ok
}

func (c *partNonceCache) set(channelID, messageID int64, nonce [24]byte) {
	if c == nil {
		return
	}
	key := partNonceKey{channelID: channelID, messageID: messageID}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.entries[key]; exists {
		c.entries[key] = nonce
		return
	}
	if len(c.order) >= maxPartNonceCacheEntries {
		evict := c.order[0]
		c.order = c.order[1:]
		delete(c.entries, evict)
	}
	c.entries[key] = nonce
	c.order = append(c.order, key)
}

type Downloader struct {
	catalog    FileCatalog
	storage    telegramstore.Storage
	keys       KeyProvider
	cache      *varccache.Cache
	nonceCache *partNonceCache
}

func NewDownloader(catalog FileCatalog, storage telegramstore.Storage, keys KeyProvider) *Downloader {
	return &Downloader{catalog: catalog, storage: storage, keys: keys, nonceCache: newPartNonceCache()}
}

// WithCache configures an application-owned sparse read cache before serving requests.
func (d *Downloader) WithCache(cache *varccache.Cache) *Downloader {
	d.cache = cache
	return d
}

type DownloadRequest struct {
	Attachment bool
	UserID     int64
	FileID     uuid.UUID
	Offset     int64
	Length     int64 // -1 means through end of file.
}

type Download struct {
	Reader      DownloadReader
	File        *sqlcgen.File
	Offset      int64
	Length      int64
	TotalSize   int64
	ContentType string
	ETag        string
}

type DownloadReader interface {
	io.Reader
	io.ReaderAt
	io.Seeker
	io.Closer
}

// ContentVersion validates encryption access even when a derived image is cached.
// Include the key identity so rotating a key cannot expose stale plaintext.
func (d *Downloader) ContentVersion(ctx context.Context, file *sqlcgen.File) (string, error) {
	version := downloadCacheVersion(file)
	if !file.Encryption {
		return version, nil
	}
	if d.keys == nil || !file.EncryptionKeyVersion.Valid {
		return "", ErrEncryptionKey
	}
	key, err := d.keys.Key(ctx, file.UserID, file.EncryptionKeyVersion.Int32)
	if err != nil || key == "" {
		return "", errors.Join(ErrEncryptionKey, err)
	}
	return version + fmt.Sprintf("/%x", sha256.Sum256([]byte(key))), nil
}

func (d *Downloader) Open(ctx context.Context, request DownloadRequest) (*Download, error) {
	if d.catalog == nil || d.storage == nil {
		return nil, ErrDownloadNotConfigured
	}
	if request.UserID <= 0 || request.FileID == uuid.Nil || request.Offset < 0 || request.Length < -1 {
		return nil, ErrInvalidDownload
	}
	if d.cache != nil && !request.Attachment {
		return d.openCached(ctx, request)
	}
	return d.openOrigin(ctx, request)
}

func (d *Downloader) openOrigin(ctx context.Context, request DownloadRequest) (*Download, error) {
	file, err := d.catalog.Get(ctx, request.UserID, request.FileID)
	if err != nil {
		return nil, err
	}
	if file.Kind != sqlcgen.FileKindFile || file.Status != sqlcgen.FileStatusActive || !file.Size.Valid || file.Size.Int64 < 0 {
		return nil, ErrInvalidDownload
	}
	parts, err := d.catalog.Parts(ctx, request.UserID, request.FileID)
	if err != nil {
		return nil, err
	}
	return d.openOriginWithParts(ctx, request, file, parts, "")
}

func (d *Downloader) openOriginWithParts(ctx context.Context, request DownloadRequest, file *sqlcgen.File, parts []*sqlcgen.FilePart, preparedKey string) (*Download, error) {
	if request.Attachment {
		ctx = telegramstore.WithAttachmentDownload(ctx)
	}
	session, err := d.openDownloadSession(ctx, request.UserID)
	if err != nil {
		return nil, err
	}
	keepSession := false
	defer func() {
		if !keepSession {
			_ = session.Close()
		}
	}()
	if err := d.resolveMissingPartSizes(ctx, session, request.UserID, request.FileID, file, parts); err != nil {
		return nil, err
	}
	segments, length, err := planSegments(parts, file.Size.Int64, request.Offset, request.Length)
	if err != nil {
		return nil, err
	}

	contentType := fileContentType(file)
	etag := fileETag(file)
	if length == 0 {
		return &Download{
			Reader: nopDownloadReader{bytes.NewReader(nil)}, File: file, Offset: request.Offset,
			Length: 0, TotalSize: file.Size.Int64, ContentType: contentType, ETag: etag,
		}, nil
	}

	encryptionKey := preparedKey
	if file.Encryption && encryptionKey == "" {
		if d.keys == nil || !file.EncryptionKeyVersion.Valid {
			return nil, ErrEncryptionKey
		}
		encryptionKey, err = d.keys.Key(ctx, request.UserID, file.EncryptionKeyVersion.Int32)
		if err != nil || encryptionKey == "" {
			return nil, errors.Join(ErrEncryptionKey, err)
		}
	}

	keepSession = true
	return &Download{
		Reader: &downloadReader{
			ctx:          ctx,
			session:      session,
			sessionOwner: true,
			userID:       request.UserID,
			file:         file,
			parts:        segments,
			length:       length,
			key:          encryptionKey,
			nonceCache:   d.nonceCache,
		}, File: file,
		Offset: request.Offset, Length: length, TotalSize: file.Size.Int64,
		ContentType: contentType, ETag: etag,
	}, nil
}

func (d *Downloader) resolveMissingPartSizes(ctx context.Context, session telegramstore.DownloadSession, userID int64, fileID uuid.UUID, file *sqlcgen.File, parts []*sqlcgen.FilePart) error {
	backfiller, _ := d.catalog.(PartSizeBackfiller)
	batchBackfiller, _ := d.catalog.(PartSizeBatchBackfiller)
	resolvedSizes := make(map[int32][2]int64)
	for _, part := range parts {
		if part == nil || (part.PlainSize.Valid && part.StoredSize.Valid) {
			continue
		}
		stored, err := session.Metadata(ctx, telegramstore.MetadataRequest{
			UserID: userID, ChannelID: part.ChannelID, MessageID: part.MessageID,
		})
		if err != nil {
			return fmt.Errorf("resolve Telegram part %d (message %d) metadata: %w", part.PartNo, part.MessageID, err)
		}
		plainSize := stored.Size
		if file.Encryption {
			plainSize, err = contentcrypto.DecryptedSize(stored.Size)
			if err != nil {
				return fmt.Errorf("derive plaintext size for part %d: %w", part.PartNo, err)
			}
		}
		part.StoredSize.Int64, part.StoredSize.Valid = stored.Size, true
		part.PlainSize.Int64, part.PlainSize.Valid = plainSize, true
		if batchBackfiller != nil {
			resolvedSizes[part.PartNo] = [2]int64{plainSize, stored.Size}
		} else if backfiller != nil {
			if err := backfiller.UpdatePartSizes(ctx, fileID, part.PartNo, plainSize, stored.Size); err != nil {
				return err
			}
		}
	}
	if batchBackfiller != nil && len(resolvedSizes) > 0 {
		if err := batchBackfiller.UpdatePartSizesMany(ctx, fileID, resolvedSizes); err != nil {
			return err
		}
	}
	return nil
}

func (d *Downloader) openDownloadSession(ctx context.Context, userID int64) (telegramstore.DownloadSession, error) {
	if opener, ok := d.storage.(telegramstore.DownloadSessionOpener); ok {
		return opener.OpenDownloadSession(ctx, userID)
	}
	return storageDownloadSession{storage: d.storage, userID: userID}, nil
}

type storageDownloadSession struct {
	storage telegramstore.Storage
	userID  int64
}

func (s storageDownloadSession) Metadata(ctx context.Context, request telegramstore.MetadataRequest) (telegramstore.StoredPart, error) {
	metadata, ok := s.storage.(telegramstore.MetadataReader)
	if !ok {
		return telegramstore.StoredPart{}, ErrDownloadNotConfigured
	}
	return metadata.Metadata(ctx, request)
}

func (s storageDownloadSession) BatchMetadata(ctx context.Context, channelID int64, messageIDs []int64) (map[int64]int64, error) {
	if batchStorage, ok := s.storage.(telegramstore.BatchMetadataStorage); ok {
		return batchStorage.BatchMetadata(ctx, s.userID, channelID, messageIDs)
	}
	return nil, errors.New("batch metadata not supported by storage")
}

func (s storageDownloadSession) OpenRange(ctx context.Context, request telegramstore.RangeRequest) (io.ReadCloser, error) {
	return s.storage.OpenRange(ctx, request)
}

func (storageDownloadSession) Close() error { return nil }

type downloadSegment struct {
	part   *sqlcgen.FilePart
	offset int64
	length int64
}

type downloadReader struct {
	ctx          context.Context
	session      telegramstore.DownloadSession
	sessionOwner bool
	userID       int64
	file         *sqlcgen.File
	parts        []downloadSegment
	length       int64
	key          string
	nonceCache   *partNonceCache

	mu             sync.Mutex
	pos            int64
	closed         bool
	reader         io.ReadCloser
	prefetchedPart int
}

func (r *downloadReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, io.ErrClosedPipe
	}
	if len(p) == 0 {
		return 0, nil
	}
	read := 0
	for read < len(p) && r.pos < r.length {
		if r.reader == nil {
			segment, segmentIdx, segmentStart, err := r.segmentAtIndex(r.pos)
			if err != nil {
				return read, err
			}
			segmentOffset := r.pos - segmentStart
			r.reader, err = r.openPartReader(segment, segment.offset+segmentOffset, segment.length-segmentOffset)
			if err != nil {
				return read, err
			}
			if nextIdx := segmentIdx + 1; nextIdx < len(r.parts) && nextIdx > r.prefetchedPart {
				r.prefetchedPart = nextIdx
				if prefetcher, ok := r.session.(telegramstore.PartPrefetcher); ok {
					nextPart := r.parts[nextIdx].part
					prefetcher.PrefetchPart(r.ctx, nextPart.ChannelID, nextPart.MessageID)
				}
			}
		}
		n, err := r.reader.Read(p[read:])
		read += n
		r.pos += int64(n)
		if errors.Is(err, io.EOF) {
			_ = r.reader.Close()
			r.reader = nil
			continue
		}
		if err != nil {
			return read, err
		}
		if n == 0 {
			return read, io.ErrNoProgress
		}
	}
	if read == 0 {
		return 0, io.EOF
	}
	return read, nil
}

func (r *downloadReader) ReadAt(p []byte, off int64) (int, error) {
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 {
		return 0, fmt.Errorf("download reader: negative offset %d", off)
	}
	if off >= r.length {
		return 0, io.EOF
	}
	want := len(p)
	if off+int64(want) > r.length {
		want = int(r.length - off)
	}

	read := 0
	for read < want {
		segment, segmentStart, err := r.segmentAt(off + int64(read))
		if err != nil {
			return read, err
		}
		segmentOffset := off + int64(read) - segmentStart
		span := min(int64(want-read), segment.length-segmentOffset)
		n, err := r.readSegmentAt(p[read:read+int(span)], segment, segmentOffset)
		read += n
		if err != nil {
			return read, err
		}
		if n != int(span) {
			return read, io.ErrUnexpectedEOF
		}
	}
	if want < len(p) {
		return read, io.EOF
	}
	return read, nil
}

func (r *downloadReader) Seek(offset int64, whence int) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return 0, io.ErrClosedPipe
	}
	var abs int64
	switch whence {
	case io.SeekStart:
		abs = offset
	case io.SeekCurrent:
		abs = r.pos + offset
	case io.SeekEnd:
		abs = r.length + offset
	default:
		return r.pos, fmt.Errorf("download reader: invalid whence %d", whence)
	}
	if abs < 0 {
		abs = 0
	}
	if abs > r.length {
		abs = r.length
	}
	if abs == r.pos {
		return r.pos, nil
	}
	if r.reader != nil {
		delta := abs - r.pos
		if delta > 0 && delta <= maxDiscardForwardSeek {
			curSeg, _, curStart, err := r.segmentAtIndex(r.pos)
			if err == nil && abs <= curStart+curSeg.length {
				discarded, discardErr := io.CopyN(io.Discard, r.reader, delta)
				if discardErr == nil && discarded == delta {
					r.pos = abs
					return r.pos, nil
				}
			}
		}
		_ = r.reader.Close()
		r.reader = nil
	}
	r.pos = abs
	return r.pos, nil
}

func (r *downloadReader) Close() error {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	if r.reader != nil {
		_ = r.reader.Close()
		r.reader = nil
	}
	r.mu.Unlock()
	if r.sessionOwner {
		return r.session.Close()
	}
	return nil
}

func (r *downloadReader) segmentAt(off int64) (downloadSegment, int64, error) {
	segment, _, start, err := r.segmentAtIndex(off)
	return segment, start, err
}

func (r *downloadReader) segmentAtIndex(off int64) (downloadSegment, int, int64, error) {
	var start int64
	for idx, segment := range r.parts {
		end := start + segment.length
		if off < end {
			return segment, idx, start, nil
		}
		start = end
	}
	return downloadSegment{}, -1, 0, io.EOF
}

func (r *downloadReader) readSegmentAt(p []byte, segment downloadSegment, off int64) (int, error) {
	span := int64(len(p))
	reader, err := r.openPartReader(segment, segment.offset+off, span)
	if err != nil {
		return 0, err
	}
	defer reader.Close()
	n, err := io.ReadFull(reader, p)
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return n, err
	}
	return n, err
}

func (r *downloadReader) openPartReader(segment downloadSegment, partOffset, span int64) (io.ReadCloser, error) {
	var reader io.ReadCloser
	var err error
	if r.file.Encryption {
		if !segment.part.Salt.Valid || segment.part.Salt.String == "" {
			return nil, ErrCorruptPartLayout
		}
		cipher, cipherErr := contentcrypto.NewCipher(r.key, segment.part.Salt.String)
		if cipherErr != nil {
			return nil, fmt.Errorf("create part cipher: %w", cipherErr)
		}
		openRange := func(openCtx context.Context, offset, limit int64) (io.ReadCloser, error) {
			return r.session.OpenRange(openCtx, telegramstore.RangeRequest{
				UserID: r.userID, ChannelID: segment.part.ChannelID, MessageID: segment.part.MessageID,
				Offset: offset, Length: limit,
			})
		}
		if r.nonceCache != nil {
			chID, msgID := segment.part.ChannelID, segment.part.MessageID
			reader, err = cipher.DecryptDataSeekWithNonceCache(
				r.ctx,
				openRange,
				partOffset,
				span,
				func() ([24]byte, bool) { return r.nonceCache.get(chID, msgID) },
				func(n [24]byte) { r.nonceCache.set(chID, msgID, n) },
			)
		} else {
			reader, err = cipher.DecryptDataSeek(r.ctx, openRange, partOffset, span)
		}
	} else {
		reader, err = r.session.OpenRange(r.ctx, telegramstore.RangeRequest{
			UserID: r.userID, ChannelID: segment.part.ChannelID, MessageID: segment.part.MessageID,
			Offset: partOffset, Length: span,
		})
	}
	if err != nil {
		return nil, fmt.Errorf("open Telegram part %d (message %d): %w", segment.part.PartNo, segment.part.MessageID, err)
	}
	return reader, nil
}

func planSegments(parts []*sqlcgen.FilePart, totalSize, offset, requestedLength int64) ([]downloadSegment, int64, error) {
	length, err := normalizeDownloadRange(totalSize, offset, requestedLength)
	if err != nil {
		return nil, 0, err
	}
	if totalSize == 0 {
		if len(parts) != 0 || offset != 0 || length != 0 {
			return nil, 0, ErrCorruptPartLayout
		}
		return nil, 0, nil
	}

	var layoutSize int64
	for index, part := range parts {
		if part == nil || part.PartNo != int32(index+1) || !part.PlainSize.Valid || part.PlainSize.Int64 <= 0 || part.ChannelID == 0 || part.MessageID <= 0 || !part.StoredSize.Valid || part.StoredSize.Int64 <= 0 {
			return nil, 0, ErrCorruptPartLayout
		}
		layoutSize += part.PlainSize.Int64
	}
	if layoutSize != totalSize {
		return nil, 0, ErrCorruptPartLayout
	}
	if length == 0 {
		return nil, 0, nil
	}

	end := offset + length
	segments := make([]downloadSegment, 0)
	var partStart int64
	for _, part := range parts {
		partEnd := partStart + part.PlainSize.Int64
		if end <= partStart {
			break
		}
		if offset < partEnd && end > partStart {
			segmentStart := max(offset, partStart)
			segmentEnd := min(end, partEnd)
			segments = append(segments, downloadSegment{
				part: part, offset: segmentStart - partStart, length: segmentEnd - segmentStart,
			})
		}
		partStart = partEnd
	}
	if len(segments) == 0 {
		return nil, 0, ErrRangeNotSatisfiable
	}
	return segments, length, nil
}

func normalizeDownloadRange(totalSize, offset, requestedLength int64) (int64, error) {
	if totalSize < 0 || offset < 0 || requestedLength < -1 || offset > totalSize {
		return 0, ErrRangeNotSatisfiable
	}
	length := requestedLength
	available := totalSize - offset
	if length == -1 || length > available {
		length = available
	}
	if length < 0 {
		return 0, ErrRangeNotSatisfiable
	}
	return length, nil
}

func fileContentType(file *sqlcgen.File) string {
	if file.MimeType.Valid && file.MimeType.String != "" {
		return file.MimeType.String
	}
	return "application/octet-stream"
}

func fileETag(file *sqlcgen.File) string {
	if file.HashValue.Valid {
		return file.HashValue.String
	}
	return ""
}

type nopDownloadReader struct {
	*bytes.Reader
}

func (nopDownloadReader) Close() error { return nil }
