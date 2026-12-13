package service

import (
	"errors"
	"fmt"
	"mobile-backend/internal/repository"
	"mobile-backend/internal/storage"
)

var (
	ErrInvalidInput       = errors.New("invalid input")
	ErrAlreadyExists      = errors.New("user already exists")
	ErrNotFound           = errors.New("user not found")
	ErrServerError        = errors.New("server error")
	ErrUnauthorized       = errors.New("unauthorized")
	ErrServiceUnavailable = errors.New("service unavailable")
	ErrConflict           = errors.New("data conflict")
	ErrUnsupportMediaType = errors.New("unsupported mediaType")
	ErrPayloadTooLarge    = errors.New("payload too large")
	ErrArgon2Busy         = errors.New("all password verification slots are busy")
)

func convertRepoError(err error) error {

	var category error

	switch {

	case errors.Is(err, repository.ErrNotFound):
		category = ErrNotFound
	case errors.Is(err, repository.ErrAlreadyExists):
		category = ErrAlreadyExists
	case errors.Is(err, repository.ErrInvalidInput):
		category = ErrInvalidInput
	case errors.Is(err, repository.ErrDatabase) || errors.Is(err, repository.ErrServerError):
		category = ErrServerError
	case errors.Is(err, repository.ErrServiceUnavailable):
		category = ErrServiceUnavailable
	case errors.Is(err, repository.ErrConflict):
		category = ErrConflict
	default:
		return err
	}

	return fmt.Errorf("%w: %v", category, err)
}

func convertStorageError(err error) error {
	var category error

	switch {
	case errors.Is(err, storage.ErrObjectNotFound):
		category = ErrNotFound
	case errors.Is(err, storage.ErrServiceUnavailable):
		category = ErrServiceUnavailable
	case errors.Is(err, storage.ErrStorage):
		category = ErrServerError
	default:
		return err
	}

	return fmt.Errorf("%w: %v", category, err)

}
