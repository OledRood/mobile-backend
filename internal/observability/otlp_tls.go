package observability

import (
	"context"
	"crypto/tls"
	"errors"
	"mobile-backend/internal/security"
	"net"
	"net/http"
	"net/url"
)

func otlpClient(endpoint, caFile, bundle string) (*http.Client, *url.URL, error) {
	origin, err := url.Parse(endpoint)
	if err != nil || origin.Scheme != "https" || origin.Hostname() == "" || origin.User != nil ||
		origin.RawQuery != "" || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") {
		return nil, nil, errors.New("managed OTLP requires an HTTPS origin")
	}
	config, err := security.LoadClientTLS(caFile)
	if err != nil {
		return nil, nil, err
	}
	config.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		// The signer replaces the combined certificate and key in one atomic move.
		identity, err := tls.LoadX509KeyPair(bundle, bundle)
		if err != nil {
			return nil, errors.New("managed OTLP client identity unavailable")
		}
		return &identity, nil
	}
	dialer := &tls.Dialer{Config: config}
	return &http.Client{
		Timeout: exportTimeout,
		Transport: &http.Transport{
			DialTLSContext: dialer.DialContext,
			DialContext: func(context.Context, string, string) (net.Conn, error) {
				return nil, errors.New("managed OTLP requires TLS")
			},
			DisableKeepAlives: true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, origin, nil
}
