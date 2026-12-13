package storage

import "errors"

var (
	ErrServiceUnavailable = errors.New("object storage unavailable")
	ErrStorage            = errors.New("storage error")
	ErrObjectNotFound     = errors.New("object not found")
)
