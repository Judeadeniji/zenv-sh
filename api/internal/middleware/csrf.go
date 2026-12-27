package middleware

import (
	"net/http"
	"net/url"
	"strings"
)

// csrfStateChangingMethods mutate state and should be protected against
// cross-site request forgery.
var csrfStateChangingMethods = map[string]bool{
	http.MethodPost:  true,
	http.MethodPut:   true,
	http.MethodPatch: true,
	http.MethodDelete: true,
}

// CSRF is defense-in-depth for SameSite=Lax session cookies.
//
// SameSite=Lax already prevents browsers from sending the session cookie on
// cross-site POST/PUT/PATCH/DELETE requests, which is the primary CSRF
// mitigation. This middleware adds a second layer: when a state-changing
// request carries an Origin or Referer header pointing at a different host than
// the request, it is rejected with 403.
//
// Requests without Origin/Referer (non-browser clients such as the SDK or curl)
// are allowed, so legitimate machine clients keep working. The SDK authenticates
// via Bearer token on /sdk/* routes (not cookies), so CSRF does not apply there.
func CSRF(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !csrfStateChangingMethods[r.Method] {
			next.ServeHTTP(w, r)
			return
		}

		if origin := r.Header.Get("Origin"); origin != "" {
			if !sameHost(origin, r.Host) {
				writeJSONError(w, http.StatusForbidden, "cross-origin request not allowed")
				return
			}
			next.ServeHTTP(w, r)
			return
		}

		if referer := r.Header.Get("Referer"); referer != "" {
			if !sameHost(referer, r.Host) {
				writeJSONError(w, http.StatusForbidden, "cross-origin request not allowed")
				return
			}
		}

		next.ServeHTTP(w, r)
	})
}

// registrableDomain returns the registrable (eTLD+1-ish) domain for a host,
// stripping a leading subdomain label. For "app.zenv.localhost" and
// "api.zenv.localhost" both yield "zenv.localhost"; for "localhost" it returns
// "localhost".
func registrableDomain(host string) string {
	// strip port
	if i := strings.IndexByte(host, ':'); i >= 0 {
		host = host[:i]
	}
	parts := strings.Split(host, ".")
	if len(parts) <= 2 {
		return host
	}
	return strings.Join(parts[len(parts)-2:], ".")
}

// sameHost reports whether u (an Origin or Referer value) is same-site with
// reqHost. Browser requests from the app origin (app.zenv.localhost) to the
// API origin (api.zenv.localhost) share a registrable domain and are allowed.
func sameHost(u, reqHost string) bool {
	parsed, err := url.Parse(u)
	if err != nil {
		return false
	}
	return registrableDomain(parsed.Host) == registrableDomain(reqHost)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + msg + `"}`))
}
