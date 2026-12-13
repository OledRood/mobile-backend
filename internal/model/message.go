package model

import "time"

type Message struct {
	ID            string
	ChatID        string
	SenderID      string
	Text          string
	AttachmentIDs []string
	CreatedAt     time.Time
}
