package handler

import (
	"mobile-backend/internal/service"
	"mobile-backend/internal/transport/http/httputils"
	"mobile-backend/internal/transport/http/middleware"
	"net/http"
)

type UserHandler struct {
	userService *service.UserService
}

func NewUserHandler(service *service.UserService) *UserHandler {
	return &UserHandler{userService: service}
}

func (h *UserHandler) CreateUser(w http.ResponseWriter, r *http.Request) {
	requestID := middleware.RequestIDFromContext(r.Context())

	req, code := httputils.Decode[userCreateRequest](w, r)

	if code != http.StatusOK {
		if code == http.StatusRequestEntityTooLarge {
			httputils.WriteServiceError(w, service.ErrPayloadTooLarge, requestID)
			return
		}
		if code == http.StatusUnsupportedMediaType {
			httputils.WriteError(w, code, httputils.ErrorDetails{Code: "unsupported_media_type", Message: "Неверный media type", RequestID: requestID})
			return
		}
		httputils.WriteError(w, code, httputils.ErrorDetails{Code: "invalid_request", Message: "Неверный запрос", RequestID: requestID})
		return
	}

	user, err := h.userService.CreateUser(r.Context(), req.Username, req.DisplayName, req.Password)

	if err != nil {
		httputils.WriteServiceError(w, err, requestID)
		return
	}

	response := convertUserModelToResponse(user)

	_ = httputils.WriteJSON[userResponse](w, http.StatusCreated, *response)

}

func (h *UserHandler) GetCurrentUser(w http.ResponseWriter, r *http.Request) {
	requestID := middleware.RequestIDFromContext(r.Context())
	userID := middleware.UserIDFromContext(r.Context())

	user, err := h.userService.GetUser(r.Context(), userID)

	if err != nil {
		httputils.WriteServiceError(w, err, requestID)
		return
	}

	response := convertUserModelToResponse(user)

	_ = httputils.WriteJSON[userResponse](w, http.StatusOK, *response)

}
