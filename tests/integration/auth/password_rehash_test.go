package auth_tests

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"mobile-backend/internal/model"
	"mobile-backend/internal/repository"
	"mobile-backend/internal/repository/postgres"
	redisrepo "mobile-backend/internal/repository/redis"
	"mobile-backend/internal/security"
	"mobile-backend/internal/service"
)

type storedPassword struct {
	hash string
	// PostgreSQL changes xmin even if an UPDATE writes the same hash back.
	version string
}

func readStoredPassword(t *testing.T, f *fixture, userID string) storedPassword {
	t.Helper()
	var stored storedPassword
	err := f.pool.QueryRow(f.ctx, `SELECT password_hash, xmin::text FROM users WHERE id = $1`, userID).
		Scan(&stored.hash, &stored.version)
	if err != nil {
		t.Fatal("cannot read fixture password hash")
	}
	return stored
}

func storeLegacyPassword(t *testing.T, f *fixture, user *model.User, password string) storedPassword {
	t.Helper()
	legacy := legacyPasswordHash(password)
	tag, err := f.pool.Exec(f.ctx, `UPDATE users SET password_hash = $1 WHERE id = $2`, legacy, user.ID)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatal("cannot install fixture password hash")
	}
	return readStoredPassword(t, f, user.ID)
}

func requireCurrentPasswordHash(t *testing.T, updated, legacy, current, password string) {
	t.Helper()
	updatedParts := strings.Split(updated, "$")
	currentParts := strings.Split(current, "$")
	if len(updatedParts) != 6 || len(currentParts) != 6 ||
		updatedParts[1] != currentParts[1] || updatedParts[2] != currentParts[2] || updatedParts[3] != currentParts[3] {
		t.Fatal("stored password hash does not match the current policy")
	}
	if updatedParts[4] == strings.Split(legacy, "$")[4] {
		t.Fatal("password upgrade reused the legacy salt")
	}
	if ok, needsRehash, err := security.VerifyPasswordWithRehashCheck(password, updated); err != nil || !ok || needsRehash {
		t.Fatal("updated hash should verify the original password without requiring another rehash")
	}
}

func TestStoragePasswordRehashUpgradesLegacyHash(t *testing.T) {
	f := newFixture(t)
	user, password := f.user(t)
	legacy := storeLegacyPassword(t, f, user, password)
	f.session(t, user, password)
	updated := readStoredPassword(t, f, user.ID)
	if updated.hash == legacy.hash {
		t.Fatal("successful login left the legacy password hash in PostgreSQL")
	}
	requireCurrentPasswordHash(t, updated.hash, legacy.hash, user.PasswordHash, password)
}

func TestStoragePasswordRehashLeavesCurrentHashUntouched(t *testing.T) {
	f := newFixture(t)
	user, password := f.user(t)
	before := readStoredPassword(t, f, user.ID)
	f.session(t, user, password)
	if after := readStoredPassword(t, f, user.ID); after != before {
		t.Fatal("successful login updated a row with a current password hash")
	}
}

func TestStoragePasswordRehashRejectsWrongPasswordWithoutUpdating(t *testing.T) {
	f := newFixture(t)
	user, password := f.user(t)
	legacy := storeLegacyPassword(t, f, user, password)
	session, err := f.auth.CreateSession(f.ctx, user.Username, password+"x", testLoginClientIP)
	if session != nil || !errors.Is(err, service.ErrUnauthorized) || f.redis.audit.writeCount() != 0 {
		t.Fatal("wrong password was not rejected before creating a session")
	}
	if after := readStoredPassword(t, f, user.ID); after != legacy {
		t.Fatal("failed login updated the password hash row")
	}
}

// Only the first lookup pauses, after it has loaded the old PostgreSQL row.
type pausedPasswordLookup struct {
	repository.UserRepository
	once   sync.Once
	loaded chan struct{}
	resume chan struct{}
}

func (r *pausedPasswordLookup) GetUserByUsername(ctx context.Context, username string) (*model.User, error) {
	user, err := r.UserRepository.GetUserByUsername(ctx, username)
	if err != nil {
		return nil, err
	}
	r.once.Do(func() {
		close(r.loaded)
		select {
		case <-r.resume:
		case <-ctx.Done():
		}
	})
	return user, ctx.Err()
}

func TestStoragePasswordRehashConcurrentLoginsKeepFirstUpgrade(t *testing.T) {
	f := newFixture(t)
	user, password := f.user(t)
	legacy := storeLegacyPassword(t, f, user, password)

	lookup := &pausedPasswordLookup{
		UserRepository: postgres.NewUserRepository(f.queries),
		loaded:         make(chan struct{}),
		resume:         make(chan struct{}),
	}
	slowAuth := service.NewAuthService(lookup, redisrepo.NewSessionRepository(f.redis.client), testLoginRateLimiter{}, time.Hour, 1)
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	finished := make(chan struct{})
	var slowSession *service.CreatedSession
	var slowErr error
	go func() {
		defer close(finished)
		slowSession, slowErr = slowAuth.CreateSession(ctx, user.Username, password, testLoginClientIP)
	}()
	defer func() {
		cancel()
		<-finished
	}()

	select {
	case <-lookup.loaded:
	case <-finished:
		t.Fatal("first login finished before loading the legacy row")
	case <-ctx.Done():
		t.Fatal("first login did not load the legacy row")
	}
	fastSession, err := f.auth.CreateSession(ctx, user.Username, password, testLoginClientIP)
	if err != nil || fastSession == nil {
		t.Fatal("second login did not create a session")
	}
	firstUpgrade := readStoredPassword(t, f, user.ID)
	if firstUpgrade.hash == legacy.hash {
		t.Fatal("second login did not install the new hash")
	}
	requireCurrentPasswordHash(t, firstUpgrade.hash, legacy.hash, user.PasswordHash, password)

	close(lookup.resume)
	select {
	case <-finished:
	case <-ctx.Done():
		t.Fatal("first login did not finish after resuming")
	}
	if slowErr != nil || slowSession == nil || slowSession.User == nil ||
		slowSession.User.ID != user.ID || slowSession.Token == fastSession.Token {
		t.Fatal("both concurrent logins should create independent sessions")
	}
	if after := readStoredPassword(t, f, user.ID); after != firstUpgrade {
		t.Fatal("login with a stale hash snapshot overwrote the first upgrade")
	}
}
