package postgres

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mobile-backend/internal/repository"
	"net"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

func convertDBError(err error) error {
	var pgErr *pgconn.PgError
	var netErr *net.OpError
	var dnsErr *net.DNSError

	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("%w: %v", repository.ErrServiceUnavailable, err)
	case errors.Is(err, pgx.ErrNoRows):
		return repository.ErrNotFound
	case errors.As(err, &pgErr):
		switch pgErr.Code {
		case "23505":
			return repository.ErrAlreadyExists
		case "53300", "57P03", "08006", "08001", "57P01", "57P02":
			return repository.ErrServiceUnavailable
		}
	case errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, pgconn.ErrConnClosed):
		return repository.ErrServiceUnavailable
	case errors.Is(err, repository.ErrInvalidInput):
		return repository.ErrInvalidInput
	case errors.As(err, &netErr):
		return repository.ErrServiceUnavailable
	case errors.As(err, &dnsErr):
		return repository.ErrServiceUnavailable
	}

	return fmt.Errorf("%w: %v", repository.ErrDatabase, err)

}
