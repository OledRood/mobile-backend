package s3

import (
	"context"
	"errors"
	"fmt"
	"mobile-backend/internal/storage"

	smithyhttp "github.com/aws/smithy-go/transport/http"
)

func convertS3Error(err error) error {
	category := storage.ErrStorage

	var sendErr *smithyhttp.RequestSendError
	var responseErr *smithyhttp.ResponseError

	switch {
	case errors.Is(err, context.Canceled):
		//Ошибка storage.ErrStorage
	case errors.Is(err, context.DeadlineExceeded) || errors.As(err, &sendErr):
		category = storage.ErrServiceUnavailable

	case errors.As(err, &responseErr):
		code := responseErr.HTTPStatusCode()
		switch code {
		case 404:
			category = storage.ErrObjectNotFound
		case 429, 500, 503, 504, 502:
			category = storage.ErrServiceUnavailable
		}
	}

	return fmt.Errorf("%w: %v", category, err)
}
