package redis

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

type LoginRateLimiter struct {
	client    *redis.Client
	ipLimit   int
	userLimit int
	window    time.Duration
}

func NewLoginRateLimiter(
	client *redis.Client,
	ipLimit, userLimit int,
	window time.Duration,
) *LoginRateLimiter {
	return &LoginRateLimiter{
		client:    client,
		ipLimit:   ipLimit,
		userLimit: userLimit,
		window:    window,
	}
}

var loginLimitScript = redis.NewScript(`
    local function blockedFor(key, limit)
        local count = tonumber(redis.call("GET", key) or "0")
        if count < limit then
            return 0
        end
        return math.max(1, redis.call("PTTL", key))
    end

    local retryMs = math.max(
        blockedFor(KEYS[1], tonumber(ARGV[1])),
        blockedFor(KEYS[2], tonumber(ARGV[2]))
    )

    if retryMs > 0 then
        return {0, retryMs}
    end

    for _, key in ipairs(KEYS) do
        if redis.call("INCR", key) == 1 then
            redis.call("PEXPIRE", key, ARGV[3])
        end
    end

    return {1, 0}
`)

func (lr *LoginRateLimiter) Allow(
	ctx context.Context,
	clientIP, username string,
) (bool, time.Duration, error) {
	keys := []string{
		"login:ip:" + clientIP,
		"login:user:" + username,
	}

	result, err := loginLimitScript.Run(
		ctx, lr.client, keys,
		lr.ipLimit, lr.userLimit, lr.window.Milliseconds(),
	).Int64Slice()
	if err != nil {
		return false, 0, convertDBError(err)
	}
	if len(result) != 2 {
		return false, 0, convertDBError(fmt.Errorf("unexpected login limiter result length: %d", len(result)))
	}

	allowed := result[0] == 1
	retryAfter := time.Duration(result[1]) * time.Millisecond
	return allowed, retryAfter, nil
}
