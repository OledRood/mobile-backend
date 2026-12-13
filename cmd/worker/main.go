package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"mobile-backend/internal/config"
	"mobile-backend/internal/database"
	"mobile-backend/internal/database/sqlc"
	"mobile-backend/internal/observability"
	"mobile-backend/internal/pipeline"
	"mobile-backend/internal/repository/postgres"
	"mobile-backend/internal/storage/s3"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("worker startup failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context) error {
	secrets, err := config.LoadServiceSecrets(ctx)
	if err != nil {
		return err
	}
	cfg, err := config.LoadPipeline()
	if err != nil {
		return err
	}
	defer observability.Start(ctx, "messenger-worker")()
	observability.WatchWorker(cfg.Concurrency)
	if cfg.BrokerURL == "" {
		return fmt.Errorf("BROKER_URL must contain an AMQPS URL")
	}
	url, storageConfig, err := secrets.LoadAttachmentCleanup()
	if err != nil {
		return err
	}
	pool, err := database.NewPostgres(ctx, url)
	if err != nil {
		return fmt.Errorf("PostgreSQL unavailable")
	}
	defer pool.Close()
	objects, err := s3.NewStorage(ctx, &storageConfig)
	if err != nil {
		return fmt.Errorf("S3 configuration invalid")
	}
	worker := pipeline.Worker{Repo: postgres.NewAttachmentRepository(sqlc.New(pool), pool), Objects: objects, Config: cfg}
	slog.Info("worker started", "concurrency", cfg.Concurrency, "prefetch_per_consumer", cfg.Prefetch)
	var lanes sync.WaitGroup
	for range cfg.Concurrency {
		lanes.Go(func() { worker.Serve(ctx) })
	}
	lanes.Wait()
	return nil
}
