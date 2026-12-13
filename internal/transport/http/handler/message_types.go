package handler

import (
	"mobile-backend/internal/model"
	"mobile-backend/internal/transport/http/httputils"
)

type messageCreateRequest struct {
	Text          string   `json:"text"`
	AttachmentIDs []string `json:"attachment_ids"`
}

type messageResponse struct {
	ID            string   `json:"id"`
	ChatID        string   `json:"chat_id"`
	SenderID      string   `json:"sender_id"`
	Text          string   `json:"text"`
	CreatedAt     string   `json:"created_at"`
	AttachmentIDs []string `json:"attachment_ids"`
}

type messageGetResponse struct {
	Items      []messageResponse `json:"items"`
	NextCursor *string           `json:"next_cursor"`
}

func convertMessageModelToResponse(message *model.Message) *messageResponse {
	attachmentIDs := message.AttachmentIDs

	if attachmentIDs == nil {
		attachmentIDs = []string{}
	}

	return &messageResponse{
		ID:            message.ID,
		ChatID:        message.ChatID,
		SenderID:      message.SenderID,
		Text:          message.Text,
		AttachmentIDs: attachmentIDs,
		CreatedAt:     httputils.FormatTime(message.CreatedAt),
	}
}
