package repository

import (
	"context"
	"mobile-backend/internal/model"
	"time"
)

type SessionRepository interface {
	Create(ctx context.Context, tokenHash []byte, userID string, sessionTTL time.Duration) (*model.Session, error)
	GetSessionByTokenHash(ctx context.Context, tokenHash []byte) (*model.Session, error)
	RevokeSession(ctx context.Context, tokenHash []byte) (int, error)
}
