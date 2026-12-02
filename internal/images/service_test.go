package images

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/divyam234/gimg/process"
	"github.com/gen2brain/vpx/webp"
)

func TestTransformCacheVersionsSizesQualityAndRestart(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var input bytes.Buffer
	img := image.NewNRGBA(image.Rect(0, 0, 80, 40))
	img.Set(10, 10, color.NRGBA{R: 255, A: 128})
	if err := png.Encode(&input, img); err != nil {
		t.Fatal(err)
	}
	var opens atomic.Int32
	source := process.Source{Key: "user/file", Version: "1", Open: func(context.Context) (io.ReadCloser, error) {
		opens.Add(1)
		return io.NopCloser(bytes.NewReader(input.Bytes())), nil
	}}
	run := func(width, height, quality int) []byte {
		t.Helper()
		var output bytes.Buffer
		if err := s.Transform(context.Background(), &output, source, width, height, quality); err != nil {
			t.Fatal(err)
		}
		config, err := webp.DecodeConfig(bytes.NewReader(output.Bytes()))
		if err != nil || config.Width > width || config.Height > height {
			t.Fatalf("output config=%+v err=%v", config, err)
		}
		return output.Bytes()
	}
	first := run(40, 40, 85)
	if got := run(40, 40, 85); !bytes.Equal(first, got) || opens.Load() != 1 {
		t.Fatal("identical request missed cache")
	}
	decoded, err := webp.Decode(bytes.NewReader(first))
	if err != nil || decoded.Bounds().Dx() != 40 || decoded.Bounds().Dy() != 20 {
		t.Fatalf("aspect ratio: %v %v", decoded, err)
	}
	_, _, _, alpha := decoded.At(0, 0).RGBA()
	if alpha != 0 {
		t.Fatal("transparency lost")
	}
	run(20, 20, 85)
	run(40, 40, 60)
	source.Version = "2"
	run(40, 40, 85)
	if opens.Load() != 4 {
		t.Fatalf("opens=%d, want four distinct variants", opens.Load())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = New(dir, 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	run(40, 40, 85)
	if opens.Load() != 4 {
		t.Fatal("disk cache did not survive restart")
	}
}

func TestConcurrentMissesOpenSourceOnce(t *testing.T) {
	s, err := New(t.TempDir(), 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var input bytes.Buffer
	if err := jpeg.Encode(&input, image.NewRGBA(image.Rect(0, 0, 40, 20)), nil); err != nil {
		t.Fatal(err)
	}
	var opens atomic.Int32
	source := process.Source{Key: "file", Version: "1", Open: func(context.Context) (io.ReadCloser, error) {
		opens.Add(1)
		return io.NopCloser(bytes.NewReader(input.Bytes())), nil
	}}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := s.Transform(context.Background(), io.Discard, source, 80, 80, 85); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if opens.Load() != 1 {
		t.Fatalf("opens=%d", opens.Load())
	}
}

func TestUncachedInvalidAndCanceledImages(t *testing.T) {
	s, err := New("", 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	source := process.Source{Key: "file", Version: "1", Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewBufferString("not an image")), nil
	}}
	if err := s.Transform(context.Background(), io.Discard, source, 20, 20, 85); err == nil {
		t.Fatal("invalid image accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Transform(ctx, io.Discard, source, 20, 20, 85); err == nil {
		t.Fatal("canceled request accepted")
	}
}

func TestJPEGOrientationAndNoUpscaling(t *testing.T) {
	s, err := New("", 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 80, 40)), nil); err != nil {
		t.Fatal(err)
	}
	// EXIF orientation 6: rotate the landscape image 90 degrees clockwise.
	exif := []byte{
		'E', 'x', 'i', 'f', 0, 0, 'I', 'I', 42, 0, 8, 0, 0, 0,
		1, 0, 0x12, 1, 3, 0, 1, 0, 0, 0, 6, 0, 0, 0, 0, 0, 0, 0,
	}
	input := append([]byte{0xff, 0xd8, 0xff, 0xe1, 0, byte(len(exif) + 2)}, exif...)
	input = append(input, encoded.Bytes()[2:]...)
	source := process.Source{Key: "oriented", Version: "1", Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(input)), nil
	}}
	for _, tc := range []struct{ size, width, height int }{{20, 10, 20}, {160, 40, 80}} {
		var output bytes.Buffer
		if err := s.Transform(context.Background(), &output, source, tc.size, tc.size, 85); err != nil {
			t.Fatal(err)
		}
		cfg, err := webp.DecodeConfig(bytes.NewReader(output.Bytes()))
		if err != nil || cfg.Width != tc.width || cfg.Height != tc.height {
			t.Fatalf("size=%d config=%+v err=%v", tc.size, cfg, err)
		}
	}
}

func TestRejectsOversizedDecodedImageBeforeAllocation(t *testing.T) {
	s, err := New("", 1<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	input := encoded.Bytes()
	binary.BigEndian.PutUint32(input[16:20], 5000)
	binary.BigEndian.PutUint32(input[20:24], 5000)
	binary.BigEndian.PutUint32(input[29:33], crc32.ChecksumIEEE(input[12:29]))
	source := process.Source{Key: "large", Version: "1", Open: func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(input)), nil
	}}
	if err := s.Transform(context.Background(), io.Discard, source, 20, 20, 85); err == nil {
		t.Fatal("accepted image exceeding the source pixel limit")
	}
}
