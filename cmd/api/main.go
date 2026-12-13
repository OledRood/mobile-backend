package main

import (
	"context"
	"errors"
	"log/slog"
	"mobile-backend/internal/config"
	"mobile-backend/internal/database"
	"mobile-backend/internal/database/sqlc"
	"mobile-backend/internal/observability"
	"mobile-backend/internal/repository/postgres"
	"mobile-backend/internal/repository/redis"
	"mobile-backend/internal/service"
	"mobile-backend/internal/storage/s3"
	httpdeliver "mobile-backend/internal/transport/http"
	"mobile-backend/internal/transport/http/handler"
	"mobile-backend/internal/transport/http/middleware"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {

	ctx := context.Background()
	secrets, err := config.LoadServiceSecrets(ctx)
	if err != nil {
		slog.Error("cannot load API secrets", "error", err)
		os.Exit(1)
	}
	cfg, err := secrets.Load()

	if err != nil {
		slog.Error("invalid configuration", "error", err)
		os.Exit(1)
	}

	apiTLS, err := loadAPITLSConfig(cfg.HTTP.TLSCAFile, cfg.HTTP.TLSCertFile, cfg.HTTP.TLSKeyFile)
	if err != nil {
		slog.Error("invalid API TLS configuration", "error", err)
		os.Exit(1)
	}

	sessionStore := cfg.Session.Store

	if sessionStore != "redis" {
		slog.Error("session store is "+sessionStore+"must redis", "error", nil)
		os.Exit(1)
	}

	defer observability.Start(ctx, "messenger-api")()
	databaseURL := cfg.Database.PostgresURL
	pool, err := database.NewPostgres(context.Background(), databaseURL)

	if err != nil {
		slog.Error("postgres error", "error", err)
		os.Exit(1)
	}
	defer pool.Close()
	if os.Getenv("PG_POOL_DIAGNOSTICS") == "1" {
		diagnosticsCtx, stopDiagnostics := context.WithCancel(context.Background())
		defer stopDiagnostics()
		go logPoolStats(diagnosticsCtx, pool)
	}

	queries := sqlc.New(pool)

	redisAddr := cfg.Database.RedisAddr

	redisClient, err := database.NewRedisTLS(ctx, redisAddr, cfg.HTTP.TLSCAFile, cfg.Database.RedisPassword)

	if err != nil {
		slog.Error("redis error", "error", err)
		os.Exit(1)
	}

	defer redisClient.Close()

	instanceID, err := os.Hostname()
	if err != nil || instanceID == "" {
		slog.Error("cannot get instance ID", "error", err)
		os.Exit(1)
	}

	s3Storage, err := s3.NewStorage(context.Background(), &cfg.S3)

	if err != nil {
		slog.Error("cannot create new storage", "error", err)
		os.Exit(1)
	}

	userRepo := postgres.NewUserRepository(queries)
	chatRepo := postgres.NewChatRepository(queries, pool)
	messageRepo := postgres.NewMessageRepository(queries, pool)
	sessionRepo := redis.NewSessionRepository(redisClient)
	attachmentRepo := postgres.NewAttachmentRepository(queries, pool, int32(cfg.JobMaxAttempts))
	loginRateLimiter := redis.NewLoginRateLimiter(redisClient, cfg.LoginRate.IPLimit, cfg.LoginRate.UserLimit, cfg.LoginRate.Window)

	authService := service.NewAuthService(userRepo, sessionRepo, loginRateLimiter, cfg.Session.TTL, cfg.LoginArgon2Slots)
	userService := service.NewUserService(userRepo)
	chatService := service.NewChatService(chatRepo, userRepo, userService)
	messageService := service.NewMessageService(messageRepo, chatService, userService)
	attachmentService := service.NewAttachmentService(attachmentRepo, chatService, s3Storage)

	healthHandler := handler.NewHealthHandler(pool, redisClient, s3Storage)
	authHandler := handler.NewAuthHandler(authService, func(ctx context.Context) ([]netip.Addr, error) {
		return net.DefaultResolver.LookupNetIP(ctx, "ip", "lb")
	})
	userHandler := handler.NewUserHandler(userService)
	chatHandler := handler.NewChatHandler(chatService)
	messageHandler := handler.NewMessageHandler(messageService)
	attachmentHandler := handler.NewAttachmentHandler(attachmentService)

	mid := middleware.NewMiddleware(authService, instanceID)
	router := httpdeliver.NewRouter(mid, authHandler, healthHandler, chatHandler, userHandler, messageHandler, attachmentHandler)

	server := &http.Server{
		Addr:              net.JoinHostPort(cfg.HTTP.Host, cfg.HTTP.Port),
		Handler:           router.Handler(),
		TLSConfig:         apiTLS,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}

	probeMux := http.NewServeMux()
	probeMux.HandleFunc("GET /health/ready", healthHandler.Ready)
	probeServer := &http.Server{
		Addr:         "127.0.0.1:8081",
		Handler:      mid.RequestID(probeMux),
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 3 * time.Second,
	}

	listener, err := net.Listen("tcp", server.Addr)
	if err != nil {
		slog.Error("server failed to start", "error", err)
		os.Exit(1)
	}
	probeListener, err := net.Listen("tcp", probeServer.Addr)
	if err != nil {
		_ = listener.Close()
		slog.Error("readiness server failed to start", "error", err)
		os.Exit(1)
	}

	slog.Info("mTLS server started", "addr", server.Addr)

	serverErr := make(chan error, 2)
	go func() {
		serverErr <- server.ServeTLS(listener, "", "")
	}()
	go func() {
		serverErr <- probeServer.Serve(probeListener)
	}()

	ctx, stop := signal.NotifyContext(
		context.Background(),
		os.Interrupt,
		syscall.SIGTERM,
	)
	defer stop()

	select {
	case <-ctx.Done():
		slog.Info("shutdown signal received")

	case err := <-serverErr:
		if !errors.Is(err, http.ErrServerClosed) {
			slog.Error("server failed", "error", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(
		context.Background(),
		15*time.Second,
	)
	defer cancel()

	if err := errors.Join(probeServer.Shutdown(shutdownCtx), server.Shutdown(shutdownCtx)); err != nil {
		slog.Error("shutdown failed", "error", err)
	}

}
