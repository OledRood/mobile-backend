package repository

import (
	"context"
	"mobile-backend/internal/model"
)

type UserRepository interface {
	Create(ctx context.Context, username, displayName string, passwordHash string) (*model.User, error)
	GetUserByID(ctx context.Context, id string) (*model.User, error)
	GetUserByUsername(ctx context.Context, username string) (*model.User, error)
	ReplacePasswordHashIfCurrent(ctx context.Context, userID, oldHash, newHash string) (bool, error)
}
