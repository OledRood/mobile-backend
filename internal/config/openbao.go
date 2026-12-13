package config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"mobile-backend/internal/security"
)

type ServiceSecrets struct {
	values map[string]string
}

func LoadServiceSecrets(ctx context.Context) (ServiceSecrets, error) {
	addr := os.Getenv("BAO_ADDR")
	if addr == "" {
		return ServiceSecrets{}, nil
	}
	endpoint, err := url.Parse(addr)
	if err != nil || endpoint.Scheme != "https" || endpoint.Hostname() == "" || endpoint.User != nil ||
		endpoint.RawQuery != "" || endpoint.Fragment != "" || strings.Trim(endpoint.Path, "/") != "" {
		return ServiceSecrets{}, errors.New("BAO_ADDR must be an HTTPS origin")
	}
	role := os.Getenv("BAO_ROLE")
	switch role {
	case "api", "worker", "relay", "maintenance":
	default:
		return ServiceSecrets{}, errors.New("invalid BAO_ROLE")
	}
	data, err := os.ReadFile(os.Getenv("BAO_APPROLE_FILE"))
	if err != nil {
		return ServiceSecrets{}, errors.New("read OpenBao AppRole credential file")
	}
	var credentials map[string]string
	if json.Unmarshal(data, &credentials) != nil || credentials["role_id"] == "" || credentials["secret_id"] == "" {
		return ServiceSecrets{}, errors.New("invalid OpenBao AppRole credential file")
	}
	tlsConfig, err := security.LoadClientTLS(os.Getenv("BAO_CACERT"))
	if err != nil {
		return ServiceSecrets{}, fmt.Errorf("load OpenBao CA: %w", err)
	}
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: &http.Transport{TLSClientConfig: tlsConfig},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	defer client.CloseIdleConnections()
	base := strings.TrimRight(endpoint.String(), "/") + "/v1/"
	login, err := json.Marshal(map[string]string{"role_id": credentials["role_id"], "secret_id": credentials["secret_id"]})
	if err != nil {
		return ServiceSecrets{}, errors.New("encode OpenBao AppRole credentials")
	}
	var authenticated struct {
		Auth struct {
			Token string `json:"client_token"`
		} `json:"auth"`
	}
	if err := baoRequest(ctx, client, "login", http.MethodPost, base+"auth/approle/login", "", login, &authenticated); err != nil {
		return ServiceSecrets{}, err
	}
	if authenticated.Auth.Token == "" {
		return ServiceSecrets{}, errors.New("missing OpenBao client token")
	}
	token := authenticated.Auth.Token
	defer func() {
		_ = baoRequest(ctx, client, "revoke token", http.MethodPost, base+"auth/token/revoke-self", token, nil, nil)
	}()

	var secret struct {
		Data struct {
			Values map[string]string `json:"data"`
		} `json:"data"`
	}
	if err := baoRequest(ctx, client, "read service secrets", http.MethodGet, base+"kv/data/mobile-backend/"+role, token, nil, &secret); err != nil {
		return ServiceSecrets{}, err
	}
	if len(secret.Data.Values) == 0 {
		return ServiceSecrets{}, errors.New("empty OpenBao service secret")
	}
	return ServiceSecrets{values: secret.Data.Values}, nil
}

func baoRequest(ctx context.Context, client *http.Client, operation, method, endpoint, token string, body []byte, result any) error {
	request, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("construct OpenBao %s request", operation)
	}
	if len(body) != 0 {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("X-Vault-Token", token)
	}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("OpenBao %s request failed", operation)
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("OpenBao %s returned HTTP %d", operation, response.StatusCode)
	}
	if result != nil && json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(result) != nil {
		return fmt.Errorf("invalid OpenBao %s response", operation)
	}
	return nil
}

func (s ServiceSecrets) read(key, fileEnv string) (string, error) {
	value := s.values[key]
	if s.values == nil {
		data, err := os.ReadFile(os.Getenv(fileEnv))
		if err != nil {
			return "", fmt.Errorf("read %s: %w", fileEnv, err)
		}
		value = string(data)
	}
	value = strings.TrimSpace(value)
	if value == "" {
		return "", fmt.Errorf("missing service secret %s", key)
	}
	return value, nil
}
