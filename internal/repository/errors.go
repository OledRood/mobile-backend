package repository

import (
	"errors"
)

var (
	ErrNotFound           = errors.New("not found")
	ErrAlreadyExists      = errors.New("already exists")
	ErrDatabase           = errors.New("database error")
	ErrInvalidInput       = errors.New("invalid input")
	ErrServiceUnavailable = errors.New("database unavailable")
	ErrServerError        = errors.New("server error")
	ErrRedisNotAnswer     = errors.New("redis not not answer")
	ErrConflict           = errors.New("data conflict")
)
