package handler

import (
	"mobile-backend/internal/model"
	"mobile-backend/internal/transport/http/httputils"
)

type userCreateRequest struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Password    string `json:"password"`
}

type userResponse struct {
	ID          string `json:"id"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	CreatedAt   string `json:"created_at"`
}

func convertUserModelToResponse(user *model.User) *userResponse {
	return &userResponse{
		ID:          user.ID,
		Username:    user.Username,
		DisplayName: user.DisplayName,
		CreatedAt:   httputils.FormatTime(user.CreatedAt),
	}
}
