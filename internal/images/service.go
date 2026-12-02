// Package images owns the process-wide image processor and its private disk cache.
package images

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	gimg "github.com/divyam234/gimg"
	"github.com/divyam234/gimg/diskcache"
	"github.com/divyam234/gimg/process"
)

const (
	MaxDimension  = 2048
	MaxInputBytes = 32 << 20
)

var ErrBusy = errors.New("image processor is busy")

type Service struct {
	processor *process.Processor
	cache     *diskcache.Cache
	requests  chan struct{}
}

func New(directory string, maxBytes int64, maxAge time.Duration) (*Service, error) {
	var cache *diskcache.Cache
	var err error
	if directory != "" {
		cache, err = diskcache.Open(diskcache.Config{
			Directory: directory, MaxBytes: maxBytes, MaxAge: maxAge, CleanupInterval: time.Minute,
		})
		if err != nil {
			return nil, fmt.Errorf("open image cache: %w", err)
		}
	}
	p, err := process.New(process.Config{
		Concurrency: 2, Workers: 2, MaxInputBytes: MaxInputBytes,
		MaxSourcePixels: 24_000_000, MaxOutputPixels: MaxDimension * MaxDimension, Cache: cache,
	})
	if err != nil {
		if cache != nil {
			_ = cache.Close()
		}
		return nil, err
	}
	return &Service{processor: p, cache: cache, requests: make(chan struct{}, 32)}, nil
}

func (s *Service) Transform(ctx context.Context, dst io.Writer, source process.Source, width, height, quality int) error {
	select {
	case s.requests <- struct{}{}:
		defer func() { <-s.requests }()
	default:
		return ErrBusy
	}
	opts := process.Options{
		Width: width, Height: height, Mode: process.Fit, Filter: gimg.Lanczos3,
		Encode: process.EncodeOptions{Format: process.WebP, Quality: quality, WebPMethod: 4},
	}
	if s.cache != nil {
		_, err := s.processor.TransformCached(ctx, dst, source, opts)
		return err
	}
	reader, err := source.Open(ctx)
	if err != nil {
		return err
	}
	defer reader.Close()
	_, err = s.processor.Transform(ctx, dst, reader, opts)
	return err
}

func (s *Service) Close() error {
	err := s.processor.Close()
	if s.cache != nil {
		err = errors.Join(err, s.cache.Close())
	}
	return err
}
