/**
 * Safely normalize an internal redirect target.
 *
 * Redirect targets can contain pathname, search, and hash (for example
 * `/orgs/123/projects/456/secrets?env=staging#latest`). Only same-origin,
 * root-relative paths are allowed so an attacker-controlled `redirect` search
 * param can never send users off-site or into protocol-relative URLs.
 */
export function safeRedirectPath(
	raw: unknown,
	fallback = "/",
	blockedPaths: readonly string[] = [],
): string {
	if (typeof raw !== "string" || raw.length === 0) return fallback
	if (!raw.startsWith("/") || raw.startsWith("//")) return fallback
	if (raw.includes("\\") || /[\u0000-\u001f\u007f]/.test(raw)) return fallback

	let parsed: URL
	try {
		parsed = new URL(raw, "http://zenv.local")
	} catch {
		return fallback
	}
	if (parsed.origin !== "http://zenv.local") return fallback

	const pathname = parsed.pathname.replace(/\/+$/, "") || "/"
	if (blockedPaths.includes(pathname)) return fallback

	return raw
}

/** Extract the string `redirect` search param from a parsed location search object. */
export function getRedirectParam(search: unknown): string | undefined {
	if (!search || typeof search !== "object") return undefined
	const value = (search as Record<string, unknown>).redirect
	return typeof value === "string" ? value : undefined
}
