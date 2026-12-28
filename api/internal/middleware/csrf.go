package middleware

import (
	"net/http"
	"net/url"
	"strings"
)

// csrfStateChangingMethods mutate state and should be protected against
// cross-site request forgery.
var csrfStateChangingMethods = map[string]bool{
	http.MethodPost:   true,
	http.MethodPut:    true,
	http.MethodPatch:  true,
	http.MethodDelete: true,
}

// trustedOrigin is one allowlisted origin, parsed from configuration.
// host may be a single-label wildcard pattern ("*.example.com"), matching
// the wildcard syntax the CORS middleware accepts in CORS_ORIGINS.
type trustedOrigin struct {
	scheme string
	host   string
}

// CSRF is defense-in-depth for SameSite=Lax session cookies.
//
// SameSite=Lax already prevents browsers from sending the session cookie on
// cross-site POST/PUT/PATCH/DELETE requests, which is the primary CSRF
// mitigation. This middleware adds a second layer for the cookie-session
// routes it is mounted on: a state-changing request is allowed only when
// its Origin (or, failing that, its Referer) is either the API's own host
// or one of the configured trusted origins (CORS_ORIGINS, e.g. the
// dashboard at https://app.example.com calling https://api.example.com in
// the documented subdomain topology). Scheme and host must both match a
// trusted origin exactly, apart from single-label wildcard hosts.
//
// Requests with neither Origin nor Referer are treated by credential type:
//   - Authorization header present: allowed. A cross-site form or fetch
//     cannot attach an Authorization header, so there is no ambient
//     credential to forge. This keeps Bearer session clients working.
//   - Session cookie present, no Authorization header: rejected. Browsers
//     send Origin on cross-origin state-changing requests, so a cookie
//     request with no Origin and no Referer is not a legitimate browser
//     flow, and allowing it would leave cookie sessions relying on
//     SameSite alone.
//   - Neither: allowed. Authentication middleware runs before CSRF on
//     these routes and rejects unauthenticated requests; there is no
//     ambient credential to protect.
//
// The SDK/CLI routes authenticate via Bearer service tokens and do not use
// this middleware, so machine clients are unaffected.
//
// A "*" entry in the trusted origins is ignored: a CORS wildcard must
// never become a CSRF allow-all.
func CSRF(trustedOrigins []string) func(http.Handler) http.Handler {
	allowlist := parseTrustedOrigins(trustedOrigins)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !csrfStateChangingMethods[r.Method] {
				next.ServeHTTP(w, r)
				return
			}

			if origin := r.Header.Get("Origin"); origin != "" {
				if !originAllowed(origin, r.Host, allowlist) {
					writeJSONError(w, http.StatusForbidden, "cross-origin request not allowed")
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			if referer := r.Header.Get("Referer"); referer != "" {
				if !originAllowed(referer, r.Host, allowlist) {
					writeJSONError(w, http.StatusForbidden, "cross-origin request not allowed")
					return
				}
				next.ServeHTTP(w, r)
				return
			}

			if hasSessionCookie(r) && r.Header.Get("Authorization") == "" {
				writeJSONError(w, http.StatusForbidden, "cross-origin request not allowed")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// parseTrustedOrigins parses configured origins ("https://app.example.com")
// into scheme/host pairs. Entries without a scheme and host, including
// "*", are dropped.
func parseTrustedOrigins(origins []string) []trustedOrigin {
	var allowlist []trustedOrigin
	for _, o := range origins {
		parsed, err := url.Parse(strings.TrimSpace(o))
		if err != nil || parsed.Scheme == "" || parsed.Host == "" {
			continue
		}
		allowlist = append(allowlist, trustedOrigin{
			scheme: strings.ToLower(parsed.Scheme),
			host:   strings.ToLower(parsed.Host),
		})
	}
	return allowlist
}

// originAllowed reports whether u (an Origin or Referer value) is the API's
// own host or matches a trusted origin's scheme and host.
func originAllowed(u, reqHost string, allowlist []trustedOrigin) bool {
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return false
	}
	if strings.EqualFold(parsed.Host, reqHost) {
		return true
	}
	scheme := strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Host)
	for _, trusted := range allowlist {
		if trusted.scheme != scheme {
			continue
		}
		if trusted.host == host || wildcardHostMatch(trusted.host, host) {
			return true
		}
	}
	return false
}

// wildcardHostMatch reports whether pattern ("*.example.com") matches host
// with exactly one label in place of the wildcard. Ports must match
// exactly, since they are part of both strings after the wildcard label.
func wildcardHostMatch(pattern, host string) bool {
	suffix, ok := strings.CutPrefix(pattern, "*.")
	if !ok {
		return false
	}
	label, rest, ok := strings.Cut(host, ".")
	return ok && label != "" && rest == suffix
}

func hasSessionCookie(r *http.Request) bool {
	for _, name := range []string{IdentitySessionCookieSecure, IdentitySessionCookie} {
		if cookie, err := r.Cookie(name); err == nil && cookie.Value != "" {
			return true
		}
	}
	return false
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"error":"` + msg + `"}`))
}
