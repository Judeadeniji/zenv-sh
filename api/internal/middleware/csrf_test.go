package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Judeadeniji/zenv-sh/api/internal/middleware"
)

// TestCSRF covers the documented subdomain topology: the dashboard at
// app.example.com calls the API at api.example.com, with the dashboard
// origin configured in CORS_ORIGINS.
func TestCSRF(t *testing.T) {
	trusted := []string{"https://app.example.com", "https://*.preview.example.com", "*"}

	tests := []struct {
		name       string
		method     string
		origin     string
		referer    string
		cookie     bool
		bearer     bool
		wantStatus int
	}{
		// Safe methods always pass, whatever the origin.
		{name: "GET cross-site origin", method: http.MethodGet, origin: "https://evil.example", cookie: true, wantStatus: http.StatusOK},
		{name: "HEAD no origin cookie", method: http.MethodHead, cookie: true, wantStatus: http.StatusOK},
		{name: "OPTIONS cross-site origin", method: http.MethodOptions, origin: "https://evil.example", cookie: true, wantStatus: http.StatusOK},

		// Allowed origins on state-changing requests.
		{name: "POST trusted app subdomain", method: http.MethodPost, origin: "https://app.example.com", cookie: true, wantStatus: http.StatusOK},
		{name: "PUT trusted app subdomain", method: http.MethodPut, origin: "https://app.example.com", cookie: true, wantStatus: http.StatusOK},
		{name: "DELETE trusted app subdomain", method: http.MethodDelete, origin: "https://app.example.com", cookie: true, wantStatus: http.StatusOK},
		{name: "POST same host as API", method: http.MethodPost, origin: "https://api.example.com", cookie: true, wantStatus: http.StatusOK},
		{name: "POST wildcard trusted subdomain", method: http.MethodPost, origin: "https://pr-1.preview.example.com", cookie: true, wantStatus: http.StatusOK},
		{name: "POST referer fallback trusted", method: http.MethodPost, referer: "https://app.example.com/projects", cookie: true, wantStatus: http.StatusOK},
		{name: "POST referer fallback same host", method: http.MethodPost, referer: "https://api.example.com/health", cookie: true, wantStatus: http.StatusOK},

		// Rejected origins.
		{name: "POST evil origin", method: http.MethodPost, origin: "https://evil.example", cookie: true, wantStatus: http.StatusForbidden},
		{name: "POST untrusted sibling subdomain", method: http.MethodPost, origin: "https://blog.example.com", cookie: true, wantStatus: http.StatusForbidden},
		{name: "POST scheme mismatch trusted host", method: http.MethodPost, origin: "http://app.example.com", cookie: true, wantStatus: http.StatusForbidden},
		{name: "POST wildcard multi-label", method: http.MethodPost, origin: "https://a.b.preview.example.com", cookie: true, wantStatus: http.StatusForbidden},
		{name: "POST null origin", method: http.MethodPost, origin: "null", cookie: true, wantStatus: http.StatusForbidden},
		{name: "POST referer fallback evil", method: http.MethodPost, referer: "https://evil.example/form", cookie: true, wantStatus: http.StatusForbidden},
		{name: "POST evil origin beats trusted referer", method: http.MethodPost, origin: "https://evil.example", referer: "https://app.example.com/", cookie: true, wantStatus: http.StatusForbidden},

		// No Origin and no Referer, by credential type.
		{name: "POST cookie no origin", method: http.MethodPost, cookie: true, wantStatus: http.StatusForbidden},
		{name: "POST bearer no origin", method: http.MethodPost, bearer: true, wantStatus: http.StatusOK},
		{name: "POST cookie and bearer no origin", method: http.MethodPost, cookie: true, bearer: true, wantStatus: http.StatusOK},
		{name: "POST no credentials no origin", method: http.MethodPost, wantStatus: http.StatusOK},
	}

	handler := middleware.CSRF(trusted)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(tt.method, "https://api.example.com/v1/secrets", nil)
			if tt.origin != "" {
				req.Header.Set("Origin", tt.origin)
			}
			if tt.referer != "" {
				req.Header.Set("Referer", tt.referer)
			}
			if tt.cookie {
				req.AddCookie(&http.Cookie{Name: middleware.IdentitySessionCookieSecure, Value: "session-token.signature"})
			}
			if tt.bearer {
				req.Header.Set("Authorization", "Bearer session-token")
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, req)
			if w.Code != tt.wantStatus {
				t.Errorf("status = %d, want %d", w.Code, tt.wantStatus)
			}
		})
	}
}

// TestCSRF_NoTrustedOriginsConfigured verifies that without CORS_ORIGINS
// only same-host origins pass: the pre-fix behavior, so a deployment that
// forgets the dashboard origin fails closed rather than open.
func TestCSRF_NoTrustedOriginsConfigured(t *testing.T) {
	handler := middleware.CSRF(nil)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	for _, tt := range []struct {
		origin     string
		wantStatus int
	}{
		{origin: "https://api.example.com", wantStatus: http.StatusOK},
		{origin: "https://app.example.com", wantStatus: http.StatusForbidden},
	} {
		req := httptest.NewRequest(http.MethodPost, "https://api.example.com/v1/secrets", nil)
		req.Header.Set("Origin", tt.origin)
		req.AddCookie(&http.Cookie{Name: middleware.IdentitySessionCookie, Value: "session-token.signature"})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tt.wantStatus {
			t.Errorf("origin %s: status = %d, want %d", tt.origin, w.Code, tt.wantStatus)
		}
	}
}
