package middleware

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"
)

const (
	// UsageReqKeyPrefix is the Redis key prefix for API request counters.
	// Key format: usage:req:{project_id}:{YYYY-MM-DD}
	UsageReqKeyPrefix = "usage:req:"

	// UsageOpsKeyPrefix is the Redis key prefix for client-side crypto op counters.
	// Key format: usage:ops:{project_id}:{YYYY-MM-DD}
	UsageOpsKeyPrefix = "usage:ops:"

	// UsageKeyTTL is how long uncounters live in Redis before drain.
	UsageKeyTTL = 90 * 24 * time.Hour
)

// usageDay returns the UTC day component for a Redis usage key.
func usageDay(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}

// meterProjectID extracts the project ID from the request — checking (in order)
// the query param, the chi path param, and the service token context.
func meterProjectID(r *http.Request) string {
	if pid := r.URL.Query().Get("project_id"); pid != "" {
		return pid
	}
	if pid := chi.URLParam(r, "projectID"); pid != "" {
		return pid
	}
	if info := GetTokenInfo(r.Context()); info != nil {
		return info.ProjectID
	}
	return ""
}

// incrUsageKey increments a Redis counter best-effort (errors ignored to not impact requests).
func incrUsageKey(r *http.Request, rdb *redis.Client, prefix, pid, day string) {
	if rdb == nil {
		return
	}
	key := prefix + pid + ":" + day
	rdb.Incr(r.Context(), key)
	rdb.Expire(r.Context(), key, UsageKeyTTL)
}

// UsageMetering increments per-project daily request counters in Redis.
// It is best-effort — Redis failures never block or fail the request.
// The project ID is resolved from the query string, the URL path, or the
// authenticated service token. Requests without a resolvable project are not counted.
func UsageMetering(rdb *redis.Client) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			pid := meterProjectID(r)
			if pid != "" {
				incrUsageKey(r, rdb, UsageReqKeyPrefix, pid, usageDay(time.Now()))
			}
			next.ServeHTTP(w, r)
		})
	}
}
