package storage

import (
	"context"
	"io"
)

type ObjectWriter interface {
	Put(ctx context.Context, key, contentType string, body io.ReadSeeker, size int64) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
}
