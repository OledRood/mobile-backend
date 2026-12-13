package repository

import (
	"context"
	"mobile-backend/internal/model"
	"time"
)

type MessageRepository interface {
	CreateMessage(ctx context.Context, chatID, senderID, text, key string, attachmentIDs []string) (*model.Message, error)
	GetMessagesByChatID(ctx context.Context, chatID string, limit int, after *MessagePosition) ([]*model.Message, error)
}

type MessagePosition struct {
	CreatedAt time.Time
	ID        string
}
