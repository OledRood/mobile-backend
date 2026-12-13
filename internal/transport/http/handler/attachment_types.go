package handler

import (
	"mobile-backend/internal/model"
	"mobile-backend/internal/transport/http/httputils"
)

type attachmentResponse struct {
	ID          string                      `json:"id"`
	ChatID      string                      `json:"chat_id"`
	OwnerID     string                      `json:"owner_id"`
	Filename    string                      `json:"filename"`
	ContentType string                      `json:"content_type"`
	SizeBytes   int64                       `json:"size_bytes"`
	SHA256      string                      `json:"sha256"`
	Status      string                      `json:"status"`
	Variants    []attachmentVariantResponse `json:"variants"`
	ErrorCode   *string                     `json:"error_code"`
	CreatedAt   string                      `json:"created_at"`
	UpdatedAt   string                      `json:"updated_at"`
}

type attachmentVariantResponse struct {
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	SizeBytes   int64  `json:"size_bytes"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	SHA256      string `json:"sha256"`
}

func convertAttachmentModelToResponse(attachment *model.Attachment) *attachmentResponse {
	variants := make([]attachmentVariantResponse, 0, len(attachment.Variants))
	for _, v := range attachment.Variants {
		variants = append(variants, attachmentVariantResponse{
			Name: v.Name, ContentType: v.ContentType, SizeBytes: v.SizeBytes,
			Width: v.Width, Height: v.Height, SHA256: v.SHA256,
		})
	}
	return &attachmentResponse{
		ID:          attachment.ID,
		ChatID:      attachment.ChatID,
		OwnerID:     attachment.OwnerID,
		Filename:    attachment.Filename,
		ContentType: attachment.ContentType,
		SizeBytes:   attachment.SizeBytes,
		SHA256:      attachment.SHA256,
		Status:      attachment.Status,
		Variants:    variants,
		ErrorCode:   attachment.ErrorCode,
		CreatedAt:   httputils.FormatTime(attachment.CreatedAt),
		UpdatedAt:   httputils.FormatTime(attachment.UpdatedAt),
	}
}
