// @vitest-environment jsdom

import { QueryClient, QueryClientProvider } from "@tanstack/react-query"
import { renderHook } from "@testing-library/react"
import { generateKeypair } from "@zenv-sh/amnesia"
import type { ReactNode } from "react"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import { useAuthStore } from "#/lib/stores/auth"
import { useCreateOrg } from "./orgs"

const mocks = vi.hoisted(() => ({
	createOrg: vi.fn(),
	deleteOrg: vi.fn(),
	get: vi.fn(),
	post: vi.fn(),
	listOrgs: vi.fn().mockResolvedValue({ data: [], error: null }),
}))

vi.mock("../auth-client", () => ({
	authClient: {
		organization: {
			create: mocks.createOrg,
			delete: mocks.deleteOrg,
			list: mocks.listOrgs,
		},
	},
}))

vi.mock("#/lib/api-client", () => ({
	api: () => ({ GET: mocks.get, POST: mocks.post }),
}))

function createWrapper() {
	const queryClient = new QueryClient({
		defaultOptions: {
			queries: { retry: false },
			mutations: { retry: false },
		},
	})
	return function Wrapper({ children }: { children: ReactNode }) {
		return <QueryClientProvider client={queryClient}>{children}</QueryClientProvider>
	}
}

describe("useCreateOrg", () => {
	beforeEach(() => {
		mocks.createOrg.mockResolvedValue({
			data: { id: "org-1", name: "Acme" },
			error: null,
		})
		mocks.deleteOrg.mockResolvedValue({ data: "org-1", error: null })
		mocks.get.mockResolvedValue({
			data: undefined,
			error: { error: "not found" },
			response: { ok: false, status: 404 },
		})
		mocks.listOrgs.mockResolvedValue({ data: [], error: null })

		const { publicKey, privateKey } = generateKeypair()
		useAuthStore.setState({
			crypto: {
				kek: new Uint8Array(32),
				dek: new Uint8Array(32),
				publicKey,
				privateKey,
			},
		})
	})

	afterEach(() => {
		vi.clearAllMocks()
		useAuthStore.getState().lock()
	})

	it("rolls back the organization when keypair upload fails", async () => {
		mocks.post.mockResolvedValue({
			error: undefined,
			response: { ok: false, status: 404 },
		})

		const { result } = renderHook(() => useCreateOrg(), { wrapper: createWrapper() })

		await expect(result.current.mutateAsync({ name: "Acme" })).rejects.toThrow(
			"Failed to initialize organization keypair (HTTP 404)",
		)
		expect(mocks.deleteOrg).toHaveBeenCalledWith({ organizationId: "org-1" })
	})

	it("rolls back the organization when keypair upload throws", async () => {
		mocks.post.mockRejectedValue(new Error("network down"))

		const { result } = renderHook(() => useCreateOrg(), { wrapper: createWrapper() })

		await expect(result.current.mutateAsync({ name: "Acme" })).rejects.toThrow("network down")
		expect(mocks.deleteOrg).toHaveBeenCalledWith({ organizationId: "org-1" })
	})

	it("reports when the organization cannot be rolled back", async () => {
		mocks.post.mockResolvedValue({
			error: { error: "organization keypair failed" },
			response: { ok: false, status: 500 },
		})
		mocks.deleteOrg.mockResolvedValue({
			data: null,
			error: { message: "Forbidden" },
		})

		const { result } = renderHook(() => useCreateOrg(), { wrapper: createWrapper() })

		await expect(result.current.mutateAsync({ name: "Acme" })).rejects.toThrow(
			"organization keypair failed. The organization was created but could not be rolled back: Forbidden",
		)
	})

	it("does not roll back when the keypair upload succeeds", async () => {
		mocks.post.mockResolvedValue({
			data: { public_key: "abc", has_grant: true },
			error: undefined,
			response: { ok: true, status: 201 },
		})

		const { result } = renderHook(() => useCreateOrg(), { wrapper: createWrapper() })

		await expect(result.current.mutateAsync({ name: "Acme" })).resolves.toMatchObject({
			id: "org-1",
		})
		expect(mocks.deleteOrg).not.toHaveBeenCalled()
	})

	it("reconciles an existing organization for the same run instead of creating a duplicate", async () => {
		mocks.listOrgs.mockResolvedValue({
			data: [
				{
					id: "org-existing",
					name: "Acme",
					metadata: { "__zenv-org": true, run_id: "run-1" },
				},
			],
			error: null,
		})
		mocks.get.mockResolvedValue({
			data: { public_key: "abc", has_grant: true },
			error: undefined,
			response: { ok: true, status: 200 },
		})

		const { result } = renderHook(() => useCreateOrg(), { wrapper: createWrapper() })

		await expect(
			result.current.mutateAsync({ name: "Acme", runId: "run-1" }),
		).resolves.toMatchObject({ id: "org-existing" })
		expect(mocks.createOrg).not.toHaveBeenCalled()
		expect(mocks.deleteOrg).not.toHaveBeenCalled()
	})
})
