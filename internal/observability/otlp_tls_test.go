package observability

import (
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestManagedOTLPRequiresHTTPS(t *testing.T) {
	var plaintextRequests atomic.Int32
	plaintext := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		plaintextRequests.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer plaintext.Close()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, plaintext.URL, http.StatusTemporaryRedirect)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	caFile := filepath.Join(t.TempDir(), "server.crt")
	certificate := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(caFile, certificate, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := otlpClient(plaintext.URL, caFile, "unused"); err == nil {
		t.Fatal("configured a plaintext OTLP origin")
	}
	client, _, err := otlpClient(server.URL, caFile, "unused")
	if err != nil {
		t.Fatal(err)
	}
	if response, err := client.Get(plaintext.URL); err == nil {
		_ = response.Body.Close()
		t.Fatal("managed OTLP transport sent a plaintext request")
	}

	response, err := client.Get(server.URL + "/redirect")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusTemporaryRedirect || plaintextRequests.Load() != 0 {
		t.Fatal("managed OTLP transport followed a redirect")
	}
}
