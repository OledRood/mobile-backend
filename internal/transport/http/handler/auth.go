package handler

import (
	"context"
	"errors"
	"io"
	"mobile-backend/internal/service"
	"mobile-backend/internal/transport/http/httputils"
	"mobile-backend/internal/transport/http/middleware"
	"net/http"
	"net/netip"
	"strconv"
	"time"
)

type AuthHandler struct {
	authService    *service.AuthService
	lookupProxyIPs func(context.Context) ([]netip.Addr, error)
}

func NewAuthHandler(authService *service.AuthService, lookupProxyIPs func(context.Context) ([]netip.Addr, error)) *AuthHandler {
	return &AuthHandler{authService: authService, lookupProxyIPs: lookupProxyIPs}
}

func (h *AuthHandler) CreateSession(w http.ResponseWriter, r *http.Request) {
	requestID := middleware.RequestIDFromContext(r.Context())

	username, password, ok := r.BasicAuth()

	if !ok {
		httputils.WriteBasicUnauthorized(w, requestID)
		return
	}

	var probe [1]byte

	n, err := r.Body.Read(probe[:])

	if n > 0 || (err != nil && !errors.Is(err, io.EOF)) {
		_ = httputils.WriteError(w, http.StatusBadRequest, httputils.ErrorDetails{
			Code:      "invalid_request",
			Message:   "Request body must be empty",
			RequestID: requestID,
		})
		return
	}

	peer, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		_ = httputils.WriteError(w, http.StatusBadRequest, httputils.ErrorDetails{
			Code:      "invalid_request",
			Message:   "Invalid request",
			RequestID: requestID,
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 300*time.Millisecond)
	lbIPs, err := h.lookupProxyIPs(ctx)
	cancel()
	if err != nil {
		_ = httputils.WriteServiceUnavailable(w, requestID)
		return
	}

	fromLB := false
	for _, lbIP := range lbIPs {
		if peer.Addr().Unmap() == lbIP.Unmap() {
			fromLB = true
			break
		}
	}

	if !fromLB {
		_ = httputils.WriteError(w, http.StatusBadRequest, httputils.ErrorDetails{
			Code:      "invalid_request",
			Message:   "Invalid request",
			RequestID: requestID,
		})
		return
	}

	var clientIP netip.Addr
	values := r.Header.Values("X-Client-IP")

	if len(values) == 1 {
		clientIP, _ = netip.ParseAddr(values[0])
	}

	if !clientIP.IsValid() || clientIP.Zone() != "" {
		_ = httputils.WriteError(w, http.StatusBadRequest, httputils.ErrorDetails{
			Code:      "invalid_request",
			Message:   "Invalid request",
			RequestID: requestID,
		})
		return
	}

	createdSession, err := h.authService.CreateSession(r.Context(), username, password, clientIP.Unmap().String())

	if err != nil {
		var rateLimitError *service.LoginRateLimitError
		switch {
		case errors.Is(err, service.ErrArgon2Busy):
			writeLoginRateLimited(w, requestID, time.Second)
			return
		case errors.As(err, &rateLimitError):
			writeLoginRateLimited(w, requestID, rateLimitError.RetryAfter)
			return
		}
		if errors.Is(err, service.ErrUnauthorized) {
			httputils.WriteBasicUnauthorized(w, requestID)
			return
		}

		httputils.WriteServiceError(w, err, requestID)
		return
	}

	response := createSessionResponse{
		Token:     createdSession.Token,
		TokenType: createdSession.TokenType,
		ExpiresAt: httputils.FormatTime(createdSession.ExpiresAt),
		User: UserResponse{
			Username:    createdSession.User.Username,
			ID:          createdSession.User.ID,
			DisplayName: createdSession.User.DisplayName,
			CreatedAt:   httputils.FormatTime(createdSession.User.CreatedAt),
		},
	}

	httputils.WriteJSON[createSessionResponse](w, http.StatusCreated, response)

}

func writeLoginRateLimited(w http.ResponseWriter, requestID string, retryAfter time.Duration) {
	seconds := max(1, int64((retryAfter+time.Second-1)/time.Second))
	w.Header().Set("Retry-After", strconv.FormatInt(seconds, 10))
	_ = httputils.WriteError(w, http.StatusTooManyRequests, httputils.ErrorDetails{
		Code:      "rate_limited",
		Message:   "Too many login attempts",
		RequestID: requestID,
	})
}

func (h *AuthHandler) DeleteSession(w http.ResponseWriter, r *http.Request) {

	requestID := middleware.RequestIDFromContext(r.Context())

	token, ok := httputils.ExtractBearerToken(r)

	if !ok {
		httputils.WriteBearerUnauthorized(w, requestID)
		return
	}

	err := h.authService.RevokeSession(r.Context(), token)

	if err != nil {
		if errors.Is(err, service.ErrUnauthorized) {
			httputils.WriteBearerUnauthorized(w, requestID)
			return
		}
		httputils.WriteServiceError(w, err, requestID)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
