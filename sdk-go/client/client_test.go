package client

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestClient_Requests(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/get", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Errorf("Expected GET, got %s", r.Method)
		}
		if r.Header.Get("Authorization") != "Bearer test-token" {
			t.Errorf("Missing or invalid token")
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	})
	mux.HandleFunc("/v1/post", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" {
			t.Errorf("Expected POST, got %s", r.Method)
		}
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["key"] != "value" {
			t.Errorf("Invalid POST body")
		}
		w.WriteHeader(http.StatusCreated)
	})

	server := httptest.NewServer(mux)
	defer server.Close()

	c := New(server.URL, "test-token")

	// Test GET
	body, code, err := c.get("/v1/get", url.Values{"q": {"search"}})
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}
	if code != http.StatusOK {
		t.Errorf("Expected 200, got %d", code)
	}
	if string(body) != `{"status":"ok"}` {
		t.Errorf("Unexpected body: %s", string(body))
	}

	// Test POST
	_, code, err = c.post("/v1/post", map[string]string{"key": "value"})
	if err != nil {
		t.Fatalf("POST failed: %v", err)
	}
	if code != http.StatusCreated {
		t.Errorf("Expected 201, got %d", code)
	}
}

func TestClient_RequestError(t *testing.T) {
	c := New("http://invalid-url-that-does-not-exist.local", "token")
	_, _, err := c.get("/v1/test", nil)
	if err == nil {
		t.Errorf("Expected error for unreachable host")
	}
}

func TestClient_RedirectDowngradeRefused(t *testing.T) {
	// Plaintext target: must never receive the token or body.
	leaked := false
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leaked = true
		t.Errorf("plaintext server received request, Authorization=%q", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer plain.Close()

	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, plain.URL+"/v1/post", http.StatusTemporaryRedirect)
	}))
	defer tls.Close()

	c := New(tls.URL, "secret-token")
	// httptest TLS uses a self-signed cert; trust it for this test only.
	c.httpClient.Transport = tls.Client().Transport

	_, _, err := c.post("/v1/post", map[string]string{"key": "value"})
	if err == nil {
		t.Fatal("expected https-to-http downgrade redirect to be refused")
	}
	if leaked {
		t.Fatal("request reached plaintext server")
	}
}

func TestClient_RedirectCrossHostRefused(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("cross-host server received request, Authorization=%q", r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	// other.URL is 127.0.0.1; redirect via "localhost" hostname from a
	// 127.0.0.1 base counts as a different hostname.
	otherLocalhost := "http://localhost" + other.URL[len("http://127.0.0.1"):]
	base := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherLocalhost+"/v1/get", http.StatusTemporaryRedirect)
	}))
	defer base.Close()

	c := New(base.URL, "secret-token")
	if _, _, err := c.get("/v1/get", nil); err == nil {
		t.Fatal("expected cross-host redirect to be refused")
	}
}

func TestClient_RedirectSameHostAllowed(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/v1/new", http.StatusTemporaryRedirect)
	})
	mux.HandleFunc("/v1/new", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret-token" {
			t.Errorf("Authorization lost on same-host redirect: %q", r.Header.Get("Authorization"))
		}
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"status":"ok"}`))
	})
	server := httptest.NewServer(mux)
	defer server.Close()

	c := New(server.URL, "secret-token")
	body, code, err := c.get("/v1/old", nil)
	if err != nil {
		t.Fatalf("same-host redirect failed: %v", err)
	}
	if code != http.StatusOK || string(body) != `{"status":"ok"}` {
		t.Errorf("got %d %q", code, body)
	}
}

func TestCheckRedirect_Policy(t *testing.T) {
	mk := func(raw string) *http.Request {
		req, err := http.NewRequest("POST", raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return req
	}
	cases := []struct {
		name    string
		via     string
		next    string
		wantErr bool
	}{
		{"https to http same host", "https://api.example.com/v1", "http://api.example.com/v1", true},
		{"https to https same host", "https://api.example.com/v1", "https://api.example.com/v2", false},
		{"http to https upgrade", "http://api.example.com/v1", "https://api.example.com/v1", false},
		{"http to http same host", "http://localhost:8080/v1", "http://localhost:8080/v2", false},
		{"https cross host", "https://api.example.com/v1", "https://evil.example/v1", true},
		{"https subdomain hop", "https://api.example.com/v1", "https://www.example.com/v1", true},
		{"hostname case differs", "https://API.example.com/v1", "https://api.example.com/v2", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := checkRedirect(mk(tc.next), []*http.Request{mk(tc.via)})
			if tc.wantErr && err == nil {
				t.Errorf("checkRedirect(%s -> %s) = nil, want error", tc.via, tc.next)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("checkRedirect(%s -> %s) = %v, want nil", tc.via, tc.next, err)
			}
		})
	}
}
