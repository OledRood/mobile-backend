package model

import "time"

type Chat struct {
	ID        string
	Title     string
	MemberIDs []string
	CreatedAt time.Time
}
