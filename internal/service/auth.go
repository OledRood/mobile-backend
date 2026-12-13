package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"mobile-backend/internal/model"
	"mobile-backend/internal/repository"
	"mobile-backend/internal/security"
	"time"
)

const tokenType = "Bearer"

type AuthService struct {
	userRepo         repository.UserRepository
	sessionRepo      repository.SessionRepository
	loginRateLimiter repository.LoginRateLimiter
	sessionTTL       time.Duration
	argon2Slots      chan struct{}
}

func NewAuthService(userRepo repository.UserRepository, sessionRepo repository.SessionRepository, loginRateLimiter repository.LoginRateLimiter, sessionTTL time.Duration, argon2Slots int) *AuthService {
	return &AuthService{
		userRepo:         userRepo,
		sessionRepo:      sessionRepo,
		loginRateLimiter: loginRateLimiter,
		sessionTTL:       sessionTTL,
		argon2Slots:      make(chan struct{}, argon2Slots),
	}
}

type LoginRateLimitError struct {
	RetryAfter time.Duration
}

func (e *LoginRateLimitError) Error() string {
	return "login rate limited"
}

func (s *AuthService) Authenticate(ctx context.Context, username, password, clientIP string) (*model.User, error) {

	userOK := checkUsername(username)
	passwordOK := checkPassword(password)

	if !userOK || !passwordOK {
		return nil, ErrUnauthorized
	}

	allowed, retryAfter, err := s.loginRateLimiter.Allow(ctx, clientIP, username)
	if err != nil {
		return nil, convertRepoError(err)
	}
	if !allowed {
		return nil, &LoginRateLimitError{RetryAfter: retryAfter}
	}

	user, err := s.userRepo.GetUserByUsername(ctx, username)

	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrUnauthorized
		}
		return nil, convertRepoError(err)
	}

	select {
	case s.argon2Slots <- struct{}{}:
		defer func() { <-s.argon2Slots }()
	default:
		return nil, ErrArgon2Busy
	}

	isVerify, needRehash, err := security.VerifyPasswordWithRehashCheck(password, user.PasswordHash)

	if err != nil {
		return nil, ErrServerError
	}

	if !isVerify {
		return nil, ErrUnauthorized
	}

	if needRehash {
		newHash, err := security.HashPassword(password)
		if err != nil {
			return nil, ErrServerError
		}
		updated, err := s.userRepo.ReplacePasswordHashIfCurrent(ctx, user.ID, user.PasswordHash, newHash)
		if err != nil {
			return nil, convertRepoError(err)
		}
		if !updated {
			user, err = s.userRepo.GetUserByID(ctx, user.ID)
			if err != nil {
				return nil, convertRepoError(err)
			}
			isVerify, _, err = security.VerifyPasswordWithRehashCheck(password, user.PasswordHash)
			if err != nil {
				return nil, convertRepoError(err)
			}
			if !isVerify {
				return nil, ErrUnauthorized
			}
			return user, nil
		}
	}

	return user, nil
}

type CreatedSession struct {
	Token     string
	TokenType string
	ExpiresAt time.Time
	User      *model.User
}

func (s *AuthService) CreateSession(ctx context.Context, username, password, clientIP string) (*CreatedSession, error) {
	user, err := s.Authenticate(ctx, username, password, clientIP)
	if err != nil {
		return nil, err
	}

	if s.sessionTTL <= 0 {
		return nil, ErrServerError
	}

	tokenBytes := make([]byte, 32)
	_, err = rand.Read(tokenBytes)
	if err != nil {
		return nil, ErrServerError
	}

	token := base64.RawURLEncoding.EncodeToString(tokenBytes)

	tokenHash := sha256.Sum256([]byte(token))

	session, err := s.sessionRepo.Create(ctx, tokenHash[:], user.ID, s.sessionTTL)

	if err != nil {
		return nil, convertRepoError(err)
	}

	createdSession := &CreatedSession{
		Token:     token,
		TokenType: tokenType,
		ExpiresAt: session.ExpiresAt,
		User:      user,
	}

	return createdSession, nil

}

func (s *AuthService) ValidateSession(ctx context.Context, token string) (string, error) {

	if token == "" {
		return "", ErrUnauthorized
	}

	tokenHash := sha256.Sum256([]byte(token))

	session, err := s.sessionRepo.GetSessionByTokenHash(ctx, tokenHash[:])
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return "", ErrUnauthorized
		}
		return "", convertRepoError(err)
	}

	if session.RevokedAt != nil {
		return "", ErrUnauthorized
	}

	if !time.Now().Before(session.ExpiresAt) {
		return "", ErrUnauthorized
	}

	return session.UserID, nil
}

func (s *AuthService) RevokeSession(ctx context.Context, token string) error {
	tokenHash := sha256.Sum256([]byte(token))

	_, err := s.sessionRepo.RevokeSession(ctx, tokenHash[:])

	if err != nil {
		return convertRepoError(err)
	}
	return nil
}
