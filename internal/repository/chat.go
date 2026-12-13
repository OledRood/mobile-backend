package repository

import (
	"context"
	"mobile-backend/internal/model"
	"time"
)

type ChatRepository interface {
	CreateChat(ctx context.Context, title string, memberIDs []string) (*model.Chat, error)
	GetChatByID(ctx context.Context, id string) (*model.Chat, error)
	GetChatsByUserID(ctx context.Context, userID string, limit int, after *ChatPosition) ([]*model.Chat, error)
}

type ChatPosition struct {
	CreatedAt time.Time
	ID        string
}
