import { describe, expect, it } from "vitest"
import { safeRedirectPath } from "#/lib/redirect"

describe("safeRedirectPath", () => {
	it("returns fallback for non-string or empty", () => {
		expect(safeRedirectPath(undefined)).toBe("/")
		expect(safeRedirectPath("")).toBe("/")
	})

	it("rejects off-site and protocol-relative URLs", () => {
		expect(safeRedirectPath("https://evil.example/x")).toBe("/")
		expect(safeRedirectPath("//evil.example/x")).toBe("/")
	})

	it("preserves pathname, search and hash for safe paths", () => {
		expect(safeRedirectPath("/orgs/1?env=dev#x")).toBe("/orgs/1?env=dev#x")
	})

	it("blocks specified paths", () => {
		expect(safeRedirectPath("/unlock", "/", ["/unlock"])).toBe("/")
	})
})
