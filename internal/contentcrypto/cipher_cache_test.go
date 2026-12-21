package contentcrypto

import (
	"bytes"
	"context"
	"io"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/tgdrive/teldrive/v2/internal/cache"
)

type memoryNonceCache struct {
	mu    sync.Mutex
	nonce [24]byte
	valid bool
}

func (m *memoryNonceCache) Get() ([24]byte, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.nonce, m.valid
}

func (m *memoryNonceCache) Set(nonce [24]byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nonce = nonce
	m.valid = true
}

func TestScryptKeyCacheConcurrentConsistency(t *testing.T) {
	t.Parallel()
	const workers = 16
	globalCache := cache.NewMemoryCache(64 * 1024)
	defer globalCache.Close()

	ciphers := make([]*Cipher, workers)
	errs := make([]error, workers)
	var wg sync.WaitGroup
	for i := range workers {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ciphers[idx], errs[idx] = NewCipherWithCache(context.Background(), "cache-test-password", "cache-test-salt", globalCache)
		}(i)
	}
	wg.Wait()

	for i := range workers {
		if errs[i] != nil {
			t.Fatalf("worker %d NewCipherWithCache error: %v", i, errs[i])
		}
		if ciphers[i].dataKey != ciphers[0].dataKey {
			t.Fatalf("worker %d derived mismatched dataKey", i)
		}
	}
}

func TestDecryptDataSeekWithNonceCacheSkipsHeaderRPC(t *testing.T) {
	t.Parallel()
	cipher, err := NewCipher("stream-password", "stream-salt")
	if err != nil {
		t.Fatalf("NewCipher: %v", err)
	}

	// Build a multi-block plaintext (3 full 64 KiB blocks + partial tail).
	plaintext := make([]byte, 3*blockDataSize+1234)
	for i := range plaintext {
		plaintext[i] = byte((i*17 + 3) % 251)
	}

	encReader, err := cipher.EncryptData(bytes.NewReader(plaintext))
	if err != nil {
		t.Fatalf("EncryptData: %v", err)
	}
	ciphertext, err := io.ReadAll(encReader)
	if err != nil {
		t.Fatalf("ReadAll encrypted: %v", err)
	}

	var openCalls atomic.Int32
	openFn := func(_ context.Context, offset, limit int64) (io.ReadCloser, error) {
		openCalls.Add(1)
		if offset > int64(len(ciphertext)) {
			offset = int64(len(ciphertext))
		}
		end := int64(len(ciphertext))
		if limit >= 0 && offset+limit < end {
			end = offset + limit
		}
		return io.NopCloser(bytes.NewReader(ciphertext[offset:end])), nil
	}

	ctx := context.Background()
	nonceCache := &memoryNonceCache{}

	// 1. First ranged open at offset > 0 with empty cache: reads 32-byte header + block range (2 open calls) and populates cache.
	offset1 := int64(blockDataSize + 500)
	limit1 := int64(4096)
	rc1, err := cipher.DecryptDataSeekWithNonceCache(ctx, openFn, offset1, limit1, nonceCache.Get, nonceCache.Set)
	if err != nil {
		t.Fatalf("first DecryptDataSeekWithNonceCache: %v", err)
	}
	got1, err := io.ReadAll(rc1)
	_ = rc1.Close()
	if err != nil {
		t.Fatalf("read first range: %v", err)
	}
	if !bytes.Equal(got1, plaintext[offset1:offset1+limit1]) {
		t.Fatalf("first range plaintext mismatch")
	}
	if gotCalls := openCalls.Load(); gotCalls != 2 {
		t.Fatalf("first ranged open calls = %d, want 2 (header + data)", gotCalls)
	}

	// 2. Second ranged open at a different offset > 0 with warm nonce cache: must make ONLY 1 open call!
	openCalls.Store(0)
	offset2 := int64(2*blockDataSize + 77)
	limit2 := int64(9000)
	rc2, err := cipher.DecryptDataSeekWithNonceCache(ctx, openFn, offset2, limit2, nonceCache.Get, nonceCache.Set)
	if err != nil {
		t.Fatalf("second DecryptDataSeekWithNonceCache: %v", err)
	}
	got2, err := io.ReadAll(rc2)
	_ = rc2.Close()
	if err != nil {
		t.Fatalf("read second range: %v", err)
	}
	if !bytes.Equal(got2, plaintext[offset2:offset2+limit2]) {
		t.Fatalf("second range plaintext mismatch")
	}
	if gotCalls := openCalls.Load(); gotCalls != 1 {
		t.Fatalf("warm-cache ranged open calls = %d, want 1 (header RPC skipped)", gotCalls)
	}

	// 3. Offset 0 with empty cache also populates the nonce cache for subsequent ranged seeks.
	freshCache := &memoryNonceCache{}
	openCalls.Store(0)
	rc0, err := cipher.DecryptDataSeekWithNonceCache(ctx, openFn, 0, 1024, freshCache.Get, freshCache.Set)
	if err != nil {
		t.Fatalf("offset 0 DecryptDataSeekWithNonceCache: %v", err)
	}
	got0, err := io.ReadAll(rc0)
	_ = rc0.Close()
	if err != nil {
		t.Fatalf("read offset 0: %v", err)
	}
	if !bytes.Equal(got0, plaintext[:1024]) {
		t.Fatalf("offset 0 plaintext mismatch")
	}
	if openCalls.Load() != 1 {
		t.Fatalf("offset 0 open calls = %d, want 1", openCalls.Load())
	}
	if _, ok := freshCache.Get(); !ok {
		t.Fatal("expected offset 0 open to populate nonce cache")
	}
}
