package middleware

import (
	"net/http"
	"time"

	"github.com/redis/go-redis/v9"
)

// UsageMetering increments a per-project daily counter in Redis for analytics/billing.
// It is best-effort: failures do not impact the request.
func UsageMetering(rdb *redis.Client) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pid := r.URL.Query().Get("project_id")
			if pid != "" && rdb != nil {
				day := time.Now().UTC().Format("2006-01-02")
				key := "usage:" + pid + ":" + day
				rdb.Incr(r.Context(), key)
				rdb.Expire(r.Context(), key, 90*24*time.Hour)
			}
			next.ServeHTTP(w, r)
		})
	}
}
