package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mobile-backend/internal/repository"
	"net"

	"github.com/redis/go-redis/v9"
)

func convertDBError(err error) error {

	category := repository.ErrDatabase

	var netErr *net.OpError

	if errors.Is(err, redis.Nil) {
		category = repository.ErrNotFound
	}
	if errors.As(err, &netErr) {
		category = repository.ErrServiceUnavailable
	}
	if errors.Is(err, context.DeadlineExceeded) {
		category = repository.ErrServiceUnavailable
	}
	if errors.Is(err, redis.ErrPoolTimeout) {
		category = repository.ErrServiceUnavailable
	}
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		category = repository.ErrServiceUnavailable
	}

	return fmt.Errorf("%w: %v", category, err)
}
