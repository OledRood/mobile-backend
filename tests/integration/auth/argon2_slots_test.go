package auth_tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"mobile-backend/internal/model"
	"mobile-backend/internal/repository"
	"mobile-backend/internal/service"
	"mobile-backend/internal/transport/http/middleware"
)

type pausedArgon2Rehash struct {
	repository.UserRepository
	legacyHash string
	started    chan struct{}
	release    chan struct{}
	once       sync.Once
}

func (r *pausedArgon2Rehash) GetUserByUsername(context.Context, string) (*model.User, error) {
	return &model.User{ID: "test-user", PasswordHash: r.legacyHash}, nil
}

func (r *pausedArgon2Rehash) ReplacePasswordHashIfCurrent(ctx context.Context, _, _, _ string) (bool, error) {
	r.once.Do(func() { close(r.started) })
	select {
	case <-r.release:
		return true, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

func TestArgon2SlotRejectsConcurrentLoginAndReleasesAfterRehash(t *testing.T) {
	const username, password = "synthetic_user", "Synthetic:password"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	users := &pausedArgon2Rehash{
		legacyHash: legacyPasswordHash(password),
		started:    make(chan struct{}),
		release:    make(chan struct{}),
	}
	auth := service.NewAuthService(users, nil, testLoginRateLimiter{}, time.Hour, 1)
	first := make(chan error, 1)
	go func() {
		_, err := auth.Authenticate(ctx, username, password, testLoginClientIP)
		first <- err
	}()
	select {
	case <-users.started:
	case err := <-first:
		t.Fatalf("first login finished before rehash was held: %v", err)
	case <-ctx.Done():
		t.Fatal("first login did not reach rehash")
	}

	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/sessions", nil).WithContext(ctx)
	request.SetBasicAuth(username, password)
	request.Header.Set("X-Client-IP", testLoginClientIP)
	recorder := httptest.NewRecorder()
	secondDone := make(chan struct{})
	go func() {
		defer close(secondDone)
		mid := middleware.NewMiddleware(auth, "auth-test")
		mid.RequestID(http.HandlerFunc(newTestAuthHandler(auth).CreateSession)).ServeHTTP(recorder, request)
	}()
	select {
	case <-secondDone:
	case <-time.After(time.Second):
		t.Fatal("second login waited for the occupied slot")
	}
	assertContractError(t, recorder, http.StatusTooManyRequests, "rate_limited")
	if recorder.Header().Get("Retry-After") != "1" {
		t.Fatal("busy login must return Retry-After: 1")
	}

	close(users.release)
	select {
	case err := <-first:
		if err != nil {
			t.Fatalf("first login failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("first login did not finish")
	}
	if _, err := auth.Authenticate(ctx, username, password, testLoginClientIP); err != nil {
		t.Fatalf("slot was not available after the first login finished: %v", err)
	}
}
