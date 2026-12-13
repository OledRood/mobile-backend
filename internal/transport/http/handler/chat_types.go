package handler

import (
	"mobile-backend/internal/model"
	"mobile-backend/internal/transport/http/httputils"
)

type chatCreateRequest struct {
	Title     string   `json:"title"`
	MemberIDs []string `json:"member_ids"`
}

type chatResponse struct {
	Title     string   `json:"title"`
	MemberIDs []string `json:"member_ids"`
	ID        string   `json:"id"`
	CreatedAt string   `json:"created_at"`
}

type chatGetByUserIDResponse struct {
	Items      []chatResponse `json:"items"`
	NextCursor *string        `json:"next_cursor"`
}

func convertChatModelToResponse(model *model.Chat) *chatResponse {
	return &chatResponse{
		Title:     model.Title,
		ID:        model.ID,
		MemberIDs: model.MemberIDs,
		CreatedAt: httputils.FormatTime(model.CreatedAt),
	}
}
