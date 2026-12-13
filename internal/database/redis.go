package database

import (
	"context"
	"errors"
	"mobile-backend/internal/security"
	"time"

	"github.com/redis/go-redis/v9"
)

func NewRedis(ctx context.Context, addr string) (*redis.Client, error) {
	return newRedis(ctx, &redis.Options{Addr: addr})
}

func NewRedisTLS(ctx context.Context, addr, caFile, password string) (*redis.Client, error) {
	tlsConfig, err := security.LoadClientTLS(caFile)
	if err != nil {
		return nil, err
	}
	if password == "" {
		return nil, errors.New("empty Redis credential")
	}
	return newRedis(ctx, &redis.Options{Addr: addr, Username: "messenger", Password: password, TLSConfig: tlsConfig})
}

func newRedis(ctx context.Context, options *redis.Options) (*redis.Client, error) {
	options.DialTimeout = 3 * time.Second
	options.ReadTimeout = 3 * time.Second
	options.WriteTimeout = 2 * time.Second
	options.PoolSize = 10
	options.PoolTimeout = 2 * time.Second
	options.ContextTimeoutEnabled = true
	client := redis.NewClient(options)

	if err := client.Ping(ctx).Err(); err != nil {
		_ = client.Close()
		return nil, err
	}

	return client, nil

}
