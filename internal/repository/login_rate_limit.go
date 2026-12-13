package repository

import (
	"context"
	"time"
)

type LoginRateLimiter interface {
	Allow(ctx context.Context, clientIP, username string) (bool, time.Duration, error)
}
