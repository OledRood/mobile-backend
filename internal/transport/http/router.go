package http

import (
	"mobile-backend/internal/transport/http/handler"
	"mobile-backend/internal/transport/http/middleware"
	"net/http"
	"strings"
)

type Router struct {
	middleware        *middleware.Middleware
	authHandler       *handler.AuthHandler
	healthHandler     *handler.HealthHandler
	chatHandler       *handler.ChatHandler
	userHandler       *handler.UserHandler
	messageHandler    *handler.MessageHandler
	attachmentHandler *handler.AttachmentHandler
}

func NewRouter(middleware *middleware.Middleware, authHandler *handler.AuthHandler, healthHandler *handler.HealthHandler, chatHandler *handler.ChatHandler, userHandler *handler.UserHandler, messageHandler *handler.MessageHandler, attachmentHandler *handler.AttachmentHandler) *Router {
	return &Router{chatHandler: chatHandler, authHandler: authHandler, healthHandler: healthHandler, middleware: middleware, userHandler: userHandler, messageHandler: messageHandler, attachmentHandler: attachmentHandler}
}

func (r *Router) Handler() http.Handler {
	mux := http.NewServeMux()
	protectedMux := http.NewServeMux()

	protectedMux.HandleFunc("/", r.healthHandler.NotFoundRoute)
	mux.HandleFunc("GET /health/live", r.healthHandler.Live)
	mux.HandleFunc("GET /health/ready", r.healthHandler.Ready)

	//Auth
	mux.HandleFunc("POST /api/v1/auth/sessions", r.authHandler.CreateSession)
	protectedMux.HandleFunc("DELETE /api/v1/auth/sessions/current", r.authHandler.DeleteSession)

	//User
	mux.HandleFunc("POST /api/v1/users", r.userHandler.CreateUser)
	protectedMux.HandleFunc("GET /api/v1/users/me", r.userHandler.GetCurrentUser)

	//Chat
	protectedMux.HandleFunc("POST /api/v1/chats", r.chatHandler.CreateChat)
	protectedMux.HandleFunc("GET /api/v1/chats", r.chatHandler.GetChatsByUserID)
	protectedMux.HandleFunc("GET /api/v1/chats/{chat_id}", r.chatHandler.GetChatByChatID)

	//Message
	protectedMux.HandleFunc("POST /api/v1/chats/{chat_id}/messages", r.messageHandler.CreateMessage)
	protectedMux.HandleFunc("GET /api/v1/chats/{chat_id}/messages", r.messageHandler.GetMessagesByChatID)

	//Attachment
	protectedMux.HandleFunc("POST /api/v1/chats/{chat_id}/attachments", r.attachmentHandler.CreateAttachment)
	protectedMux.HandleFunc("GET /api/v1/attachments/{attachment_id}", r.attachmentHandler.GetAttachment)
	protectedMux.HandleFunc("GET /api/v1/attachments/{attachment_id}/content", r.attachmentHandler.GetAttachmentContent)

	mux.Handle("/api/v1/", r.middleware.Auth(protectedMux))
	routeFor := func(req *http.Request) string {
		_, pattern := mux.Handler(req)
		if pattern == "/api/v1/" {
			_, pattern = protectedMux.Handler(req)
		}
		if pattern == "" || pattern == "/" {
			return "unmatched"
		}
		if _, route, ok := strings.Cut(pattern, " "); ok {
			return route
		}
		return pattern
	}
	return r.middleware.InstanceID(r.middleware.RequestID(
		r.middleware.Logging(mux, routeFor),
	))
}
