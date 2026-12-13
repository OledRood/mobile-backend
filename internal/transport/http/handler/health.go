package handler

import (
	"context"
	"log/slog"
	"mobile-backend/internal/storage/s3"
	"mobile-backend/internal/transport/http/httputils"
	"mobile-backend/internal/transport/http/middleware"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
)

type HealthHandler struct {
	pool        *pgxpool.Pool
	redisClient *redis.Client
	s3Storage   *s3.Storage
}

func NewHealthHandler(pool *pgxpool.Pool, redisClient *redis.Client, s3Storage *s3.Storage) *HealthHandler {
	return &HealthHandler{pool: pool, redisClient: redisClient, s3Storage: s3Storage}
}

func (h *HealthHandler) Live(w http.ResponseWriter, r *http.Request) {
	response := HealthResponse{Status: "ok"}
	err := httputils.WriteJSON[HealthResponse](w, http.StatusOK, response)
	if err != nil {
		slog.Error("failed to write health response", "error", err)
	}
}

func (h *HealthHandler) Ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()

	requestID := middleware.RequestIDFromContext(r.Context())
	if err := h.pool.Ping(ctx); err != nil {
		slog.Error("database readiness check failed", "error", err)
		if writeErr := httputils.WriteServiceUnavailable(w, requestID); writeErr != nil {
			slog.Error("failed to write readiness response", "error", writeErr)
		}
		return
	}

	if err := h.redisClient.Ping(ctx).Err(); err != nil {
		slog.Error("redis readiness check failed", "error", err)
		if writeErr := httputils.WriteServiceUnavailable(w, requestID); writeErr != nil {
			slog.Error("failed to write readiness response", "error", writeErr)
		}
		return
	}

	if err := h.s3Storage.Check(ctx); err != nil {
		slog.Error("s3 storage check failed", "error", err)
		if writeErr := httputils.WriteServiceUnavailable(w, requestID); writeErr != nil {
			slog.Error("failed to write readiness response", "error", writeErr)
		}
		return
	}

	response := HealthResponse{Status: "ok"}
	err := httputils.WriteJSON[HealthResponse](w, http.StatusOK, response)
	if err != nil {
		slog.Error("failed to write health response", "error", err)
	}

}

func (h *HealthHandler) NotFoundRoute(w http.ResponseWriter, r *http.Request) {
	requestID := middleware.RequestIDFromContext(r.Context())

	err := httputils.WriteError(
		w,
		http.StatusNotFound,
		httputils.ErrorDetails{
			Code:      "not_found",
			Message:   "Not Found",
			RequestID: requestID,
		},
	)
	if err != nil {
		slog.Error("failed to write not found response", "error", err)
	}
}
