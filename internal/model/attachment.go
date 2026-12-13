package model

import "time"

type Attachment struct {
	ID              string
	ChatID          string
	OwnerID         string
	Filename        string
	ObjectKey       string
	StagingKey      string
	ErrorCode       *string
	Variants        []AttachmentVariant
	ContentType     string
	SizeBytes       int64
	SHA256          string
	Status          string
	PipelineVersion int32
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

type AttachmentVariant struct {
	Name        string
	ObjectKey   string
	ContentType string
	SizeBytes   int64
	Width       int
	Height      int
	SHA256      string
}
