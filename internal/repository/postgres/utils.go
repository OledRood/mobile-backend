package postgres

import (
	"context"
	"mobile-backend/internal/repository"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

func getUUIDFromString(id string) (*pgtype.UUID, error) {
	var uuidID pgtype.UUID

	if err := uuidID.Scan(id); err != nil {
		return nil, repository.ErrInvalidInput
	}

	return &uuidID, nil
}

func rollbackTx(ctx context.Context, tx pgx.Tx) {
	rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	_ = tx.Rollback(rollbackCtx)
}
