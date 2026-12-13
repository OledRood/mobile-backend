package auth_tests

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"mobile-backend/internal/database/sqlc"
	repoerrors "mobile-backend/internal/repository"
	repository "mobile-backend/internal/repository/postgres"
	"mobile-backend/internal/service"
	"mobile-backend/internal/storage/s3"
	httptransport "mobile-backend/internal/transport/http"
	"mobile-backend/internal/transport/http/handler"
	"mobile-backend/internal/transport/http/middleware"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const testLoginClientIP = "192.0.2.10"

type testLoginRateLimiter struct {
	retryAfter time.Duration
	err        error
}

func (l testLoginRateLimiter) Allow(context.Context, string, string) (bool, time.Duration, error) {
	return l.retryAfter == 0 && l.err == nil, l.retryAfter, l.err
}

func newTestAuthHandler(auth *service.AuthService) *handler.AuthHandler {
	return handler.NewAuthHandler(auth, func(context.Context) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("192.0.2.1"), netip.MustParseAddr("127.0.0.1"), netip.IPv6Loopback()}, nil
	})
}

const healthFixtureBucket = "health-fixture"

type readyS3Client struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (s *readyS3Client) Do(req *http.Request) (*http.Response, error) {
	bucketPath := "/" + healthFixtureBucket
	response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: http.NoBody}
	if req.Method == http.MethodHead && req.URL.Path == bucketPath {
		return response, nil
	}
	if !strings.HasPrefix(req.URL.Path, bucketPath+"/attachments/") {
		return nil, fmt.Errorf("unexpected path in S3 fixture")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch req.Method {
	case http.MethodPut:
		defer req.Body.Close()
		data, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		s.objects[req.URL.Path] = data
	case http.MethodGet:
		data, ok := s.objects[req.URL.Path]
		if !ok {
			response.StatusCode = http.StatusNotFound
			return response, nil
		}
		response.Body = io.NopCloser(bytes.NewReader(data))
		response.ContentLength = int64(len(data))
	default:
		return nil, fmt.Errorf("unexpected method in S3 fixture")
	}
	return response, nil
}

// Supply local S3 responses for readiness and the attachment upload in the HTTP smoke test.
func readyS3Storage() *s3.Storage {
	return &s3.Storage{
		Bucket: healthFixtureBucket,
		Client: awss3.New(awss3.Options{
			Region:       "us-east-1",
			BaseEndpoint: aws.String("http://s3-fixture.invalid"),
			UsePathStyle: true,
			Credentials:  aws.AnonymousCredentials{},
			HTTPClient:   &readyS3Client{objects: make(map[string][]byte)},
		}),
	}
}

type unavailableDB struct{}
type unavailableRow struct{}

func (unavailableRow) Scan(...any) error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: syscall.ECONNREFUSED}
}

func (unavailableDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, unavailableRow{}.Scan()
}

func (unavailableDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, unavailableRow{}.Scan()
}

func (unavailableDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return unavailableRow{}
}

func TestSQLUnavailableLoginStopsBeforeSessionCreation(t *testing.T) {
	queries := sqlc.New(unavailableDB{})
	auth := service.NewAuthService(repository.NewUserRepository(queries), nil, testLoginRateLimiter{}, time.Hour, 1)
	mid := middleware.NewMiddleware(auth, "auth-test")
	request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/sessions", nil)
	request.SetBasicAuth("synthetic_user", "Synthetic:password")
	request.Header.Set("X-Client-IP", testLoginClientIP)
	recorder := httptest.NewRecorder()
	mid.RequestID(http.HandlerFunc(newTestAuthHandler(auth).CreateSession)).ServeHTTP(recorder, request)
	assertContractError(t, recorder, 503, "unavailable")
}

func TestLoginLimiterStopsBeforeAuthentication(t *testing.T) {
	for _, tc := range []struct {
		name       string
		limiter    testLoginRateLimiter
		status     int
		code       string
		retryAfter string
	}{
		{"rate limited", testLoginRateLimiter{retryAfter: 1200 * time.Millisecond}, 429, "rate_limited", "2"},
		{"Redis unavailable", testLoginRateLimiter{err: repoerrors.ErrServiceUnavailable}, 503, "unavailable", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auth := service.NewAuthService(nil, nil, tc.limiter, time.Hour, 1)
			mid := middleware.NewMiddleware(auth, "auth-test")
			request := httptest.NewRequest(http.MethodPost, "/api/v1/auth/sessions", nil)
			request.SetBasicAuth("synthetic_user", "Synthetic:password")
			request.Header.Set("X-Client-IP", testLoginClientIP)
			recorder := httptest.NewRecorder()
			mid.RequestID(http.HandlerFunc(newTestAuthHandler(auth).CreateSession)).ServeHTTP(recorder, request)
			assertContractError(t, recorder, tc.status, tc.code)
			if recorder.Header().Get("Retry-After") != tc.retryAfter {
				t.Fatalf("expected Retry-After %q", tc.retryAfter)
			}
		})
	}
}

func TestMiddlewareMalformedAuthWritesExactlyOneError(t *testing.T) {
	// Invalid syntax must be rejected before asking an auth service or DB.
	// A nil service deliberately makes an accidental dependency call visible.
	mid := middleware.NewMiddleware(nil, "auth-test")
	for _, header := range []string{"", "Basic invalid", "Bearer", "Bearer ",
		"Bearer invalid token", "Digest invalid"} {
		t.Run("malformed", func(t *testing.T) {
			nextCalled := false
			next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { nextCalled = true })
			request := httptest.NewRequest(http.MethodGet, "/api/v1/users/me", nil)
			request.Header.Set("Authorization", header)
			recorder := httptest.NewRecorder()
			mid.RequestID(mid.Auth(next)).ServeHTTP(recorder, request)
			if nextCalled || recorder.Code != http.StatusUnauthorized {
				t.Fatal("malformed auth reached business handler or did not yield 401")
			}
			if recorder.Header().Get("WWW-Authenticate") != "Bearer realm=\"messenger\"" {
				t.Fatal("missing contract Bearer challenge")
			}
			var payload struct {
				Error struct {
					Code      string `json:"code"`
					RequestID string `json:"request_id"`
				} `json:"error"`
			}
			decoder := json.NewDecoder(recorder.Body)
			if err := decoder.Decode(&payload); err != nil {
				t.Fatal("401 is not one valid JSON object")
			}
			if err := decoder.Decode(new(any)); err != io.EOF {
				t.Fatal("middleware wrote more than one response after 401")
			}
			if payload.Error.Code != "unauthorized" || payload.Error.RequestID == "" ||
				payload.Error.RequestID != recorder.Header().Get("X-Request-Id") {
				t.Fatal("error request ID or code violates contract")
			}
		})
	}
}

func TestStorageHTTPAuthRoutingAndLogout(t *testing.T) {
	f := newFixture(t)
	user, password := f.user(t)
	userRepo := repository.NewUserRepository(f.queries)
	chatRepo := repository.NewChatRepository(f.queries, f.pool)
	chatService := service.NewChatService(chatRepo, userRepo, f.users)
	messageService := service.NewMessageService(repository.NewMessageRepository(f.queries, f.pool), chatService, f.users)
	objects := readyS3Storage()
	attachmentService := service.NewAttachmentService(repository.NewAttachmentRepository(f.queries, f.pool), chatService, objects)
	router := httptransport.NewRouter(
		middleware.NewMiddleware(f.auth, "auth-test"), newTestAuthHandler(f.auth),
		handler.NewHealthHandler(f.pool, f.redis.client, objects),
		handler.NewChatHandler(chatService), handler.NewUserHandler(f.users),
		handler.NewMessageHandler(messageService),
		handler.NewAttachmentHandler(attachmentService),
	).Handler()

	call := func(method, path, token string, login bool) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, nil)
		if login {
			request.SetBasicAuth(user.Username, password)
			request.Header.Set("X-Client-IP", testLoginClientIP)
		} else if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, request)
		if recorder.Header().Get("X-Request-Id") == "" {
			t.Fatal("auth response missing X-Request-Id")
		}
		return recorder
	}
	defer func() {
		if recover() != nil {
			t.Error("auth router panicked; check constructor/handler wiring")
		}
	}()
	response := call("POST", "/api/v1/auth/sessions", "", true)
	if response.Code != 201 {
		t.Fatal("Basic login route did not return 201")
	}
	var session struct {
		Token     string `json:"token"`
		TokenType string `json:"token_type"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &session); err != nil ||
		session.Token == "" || session.TokenType != "Bearer" {
		t.Fatal("login route returned invalid session")
	}
	other := f.session(t, user, password)
	response = call("GET", "/api/v1/users/me", session.Token, false)
	if response.Code != 200 || strings.Contains(response.Body.String(), "password") {
		t.Fatal("Bearer user route failed or exposed password fields")
	}
	response = call("DELETE", "/api/v1/auth/sessions/current", session.Token, false)
	if response.Code != 204 || response.Body.Len() != 0 {
		t.Fatal("contract logout path must return empty 204")
	}
	for _, route := range [][2]string{
		{"GET", "/api/v1/users/me"}, {"DELETE", "/api/v1/auth/sessions/current"},
	} {
		response = call(route[0], route[1], session.Token, false)
		if response.Code != 401 || response.Header().Get("WWW-Authenticate") != "Bearer realm=\"messenger\"" {
			t.Fatal("revoked token was accepted or challenged with wrong scheme")
		}
	}
	if response := call("GET", "/api/v1/users/me", other.Token, false); response.Code != 200 {
		t.Fatal("logout invalidated an independent session of the same user")
	}

}
