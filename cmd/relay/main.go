package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"mobile-backend/internal/broker"
	"mobile-backend/internal/config"
	"mobile-backend/internal/database"
	"mobile-backend/internal/database/sqlc"
	"mobile-backend/internal/fault"
	"mobile-backend/internal/observability"
	"mobile-backend/internal/repository/postgres"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		slog.Error("relay startup failed", "error", err)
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
	defer observability.Start(ctx, "messenger-relay")()
	if cfg.BrokerURL == "" {
		return fmt.Errorf("BROKER_URL must contain an AMQPS URL")
	}
	url, err := secrets.LoadPostgresURL()
	if err != nil {
		return err
	}
	pool, err := database.NewPostgres(ctx, url)
	if err != nil {
		return fmt.Errorf("PostgreSQL unavailable")
	}
	defer pool.Close()
	queries := sqlc.New(pool)
	repo := postgres.NewAttachmentRepository(queries, pool)
	sampled := make(chan struct{})
	go func() {
		defer close(sampled)
		sampleQueue(ctx, queries, observability.WatchQueue(broker.Queue))
	}()

	recovered := make(chan struct{})
	go func() {
		defer close(recovered)
		for ctx.Err() == nil {
			if n, err := repo.EnqueueExpiredLeases(ctx, 32); err != nil && ctx.Err() == nil {
				slog.Warn("lease recovery failed", "error", err)
			} else if n > 0 {
				slog.Info("expired leases enqueued", "count", n)
			}
			select {
			case <-ctx.Done():
			case <-time.After(250 * time.Millisecond):
			}
		}
	}()
	for ctx.Err() == nil {
		if err := publish(ctx, repo, cfg); err != nil && ctx.Err() == nil {
			slog.Warn("relay reconnecting", "error", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(500 * time.Millisecond):
		}
	}
	<-recovered
	<-sampled
	return nil
}

func publish(ctx context.Context, repo *postgres.AttachmentRepository, cfg config.Pipeline) error {
	conn, ch, err := broker.Connect(cfg.BrokerURL, cfg.BrokerCAFile, cfg.BrokerCertFile, cfg.BrokerKeyFile)
	if err != nil {
		return err
	}
	defer broker.Close(conn)
	publisher, err := broker.NewPublisher(ch)
	if err != nil {
		return err
	}
	for ctx.Err() == nil {
		sent, err := repo.PublishPending(ctx, func(txCtx context.Context, event sqlc.Outbox) error {
			if err := fault.Pause(txCtx, "before_publish", event.JobID.String()); err != nil {
				return err
			}
			if err := publishEvent(txCtx, publisher, event); err != nil {
				return err
			}
			return fault.Pause(txCtx, "after_publish", event.JobID.String())
		})
		if err != nil {
			return err
		}
		if !sent {
			if conn.IsClosed() {
				return fmt.Errorf("RabbitMQ connection closed")
			}
			select {
			case <-ctx.Done():
			case <-time.After(150 * time.Millisecond):
			}
		}
	}
	return nil
}

func sampleQueue(ctx context.Context, queries *sqlc.Queries, observe func(observability.QueueSample)) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		sampledAt := time.Now()
		queryCtx, cancel := context.WithTimeout(ctx, 800*time.Millisecond)
		row, err := queries.GetQueueStats(queryCtx)
		cancel()
		if err == nil {
			observe(observability.QueueSample{Depth: row.Depth, OldestSeconds: row.OldestSeconds, At: sampledAt})
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
}

func publishEvent(ctx context.Context, publisher *broker.Publisher, event sqlc.Outbox) (err error) {
	var payload map[string]json.RawMessage
	if err := json.Unmarshal(event.Payload, &payload); err != nil {
		return err
	}
	if payload == nil {
		return fmt.Errorf("outbox payload must be an object")
	}
	var traceparent, tracestate string
	_ = json.Unmarshal(payload["traceparent"], &traceparent)
	_ = json.Unmarshal(payload["tracestate"], &tracestate)

	ctx = observability.JobContext(ctx, traceparent, tracestate)
	ctx, span := observability.Tracer.Start(ctx, "rabbitmq.publish",
		trace.WithSpanKind(trace.SpanKindProducer), trace.WithAttributes(
			attribute.String("messaging.system", "rabbitmq"),
			attribute.String("messaging.destination.name", broker.Queue),
			attribute.String("messaging.operation.name", "publish"),
			attribute.String("messaging.message.id", event.JobID.String()),
		))
	defer func() { observability.End(span, err) }()
	carrier := observability.Carrier(ctx)
	for _, key := range []string{"traceparent", "tracestate"} {
		if value := carrier.Get(key); value != "" {
			payload[key], _ = json.Marshal(value)
		} else {
			delete(payload, key)
		}
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	confirmCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return publisher.Publish(confirmCtx, event.ID.String(), body)
}
