package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// Healthcheckers probe with HEAD (wget --spider) as well as GET. Chi does
// not answer HEAD for GET routes, so both must be registered; otherwise a
// healthy API is marked unhealthy and dependents never start.
func TestHealthHandlerGetAndHead(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/health", healthHandler)
	r.Head("/health", healthHandler)

	for _, method := range []string{http.MethodGet, http.MethodHead} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, "/health", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("%s /health: expected 200, got %d", method, rec.Code)
		}
	}
}
