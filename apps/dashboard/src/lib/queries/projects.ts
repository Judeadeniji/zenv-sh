import {
	keepPreviousData,
	queryOptions,
	useMutation,
	useQuery,
	useQueryClient,
} from "@tanstack/react-query"
import {
	generateKey,
	generateSalt,
	unwrapKey,
	unwrapWithPrivateKey,
	wrapKey,
	wrapWithPublicKey,
} from "@zenv-sh/amnesia"
import { api } from "#/lib/api-client"
import { deriveKeysAsync } from "#/lib/derive-keys"
import { fromBase64, toBase64, unpack } from "#/lib/encoding"
import { mutationKeys, queryKeys } from "#/lib/keys"
import { useAuthStore } from "#/lib/stores/auth"

export function projectsQueryOptions(
	orgId: string,
	opts?: {
		page?: number
		per_page?: number
		sort_by?: string
		sort_dir?: "asc" | "desc"
		search?: string
	},
) {
	return queryOptions({
		queryKey: queryKeys.projects.list(orgId, opts),
		queryFn: async ({ signal }) => {
			const { data, error } = await api().GET("/projects", {
				params: { query: { organization_id: orgId, ...opts } },
				signal,
			})
			if (error || !data) throw new Error("Failed to fetch projects")
			return data
		},
		staleTime: 30_000,
		placeholderData: keepPreviousData,
	})
}

export function projectQueryOptions(projectId: string) {
	return queryOptions({
		queryKey: queryKeys.projects.detail(projectId),
		queryFn: async ({ signal }) => {
			const { data, error } = await api().GET("/projects/{projectID}", {
				params: { path: { projectID: projectId } },
				signal,
			})
			if (error || !data) throw new Error("Failed to fetch project")
			return data
		},
		staleTime: 30_000,
	})
}

/**
 * Create a project with client-side crypto material.
 *
 * Generates: project salt, project DEK, wraps DEK with a project KEK derived
 * from a random Project Vault Key, then wraps the Project Vault Key with the
 * user's public key for key grant storage.
 *
 * Returns the plaintext Project Vault Key (shown once at creation).
 */
export function useCreateProject() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.projects.create,
		mutationFn: async ({
			name,
			orgId,
			projectId,
		}: {
			name: string
			orgId: string
			projectId?: string
		}) => {
			const { crypto } = useAuthStore.getState()
			if (!crypto) throw new Error("Vault must be unlocked")

			// Generate project crypto material
			const projectSalt = generateSalt()
			const projectDEK = generateKey()

			// Generate a random Project Vault Key and derive a KEK from it
			const projectVaultKeyBytes = generateKey()
			const projectVaultKey = toBase64(projectVaultKeyBytes)
			const { kek: projectKEK } = await deriveKeysAsync(projectVaultKey, projectSalt, "passphrase")

			// Wrap project DEK with project KEK
			const { ciphertext: wdCt, nonce: wdNonce } = await wrapKey(projectDEK, projectKEK)
			const wrappedProjectDEK = new Uint8Array(wdNonce.length + wdCt.length)
			wrappedProjectDEK.set(wdNonce, 0)
			wrappedProjectDEK.set(wdCt, wdNonce.length)

			// Prefer an org-scoped grant when the org has a keypair and the caller
			// holds a wrapped org private key; otherwise fall back to a user grant.
			let grantScope: "org" | "user" = "user"
			let recipientPublicKey = crypto.publicKey
			const { data: orgKeypair, response: keypairResponse } = await api().GET(
				"/orgs/{orgID}/keypair",
				{ params: { path: { orgID: orgId } } },
			)
			if (keypairResponse.ok && orgKeypair?.public_key && orgKeypair.has_grant) {
				grantScope = "org"
				recipientPublicKey = fromBase64(orgKeypair.public_key)
			}

			// Wrap Project Vault Key with the recipient public key (org or member)
			const wrappedProjectVaultKey = wrapWithPublicKey(
				new TextEncoder().encode(projectVaultKey),
				recipientPublicKey,
			)

			const { data, error } = await api().POST("/projects", {
				body: {
					...(projectId ? { project_id: projectId } : {}),
					name,
					organization_id: orgId,
					project_salt: toBase64(projectSalt),
					wrapped_project_dek: toBase64(wrappedProjectDEK),
					wrapped_project_vault_key: toBase64(wrappedProjectVaultKey),
					grant_scope: grantScope,
				},
			})
			if (error || !data) {
				throw new Error((error as { error?: string })?.error || "Failed to create project")
			}

			return { ...data, projectVaultKey }
		},
		onSuccess: async (_, { orgId }) => {
			await qc.invalidateQueries({ queryKey: queryKeys.projects.list(orgId) })
		},
	})
}

export function useDeleteProject() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.projects.delete,
		mutationFn: async ({ projectId }: { projectId: string }) => {
			const { error } = await api().DELETE("/projects/{projectID}", {
				params: { path: { projectID: projectId } },
			})
			if (error) throw new Error("Failed to delete project")
		},
		onSuccess: async () => {
			await qc.invalidateQueries({ queryKey: ["projects"] })
		},
	})
}

/**
 * Unwrap a Project Vault Key grant.
 *
 * Org-scoped grants wrap the Project Vault Key with the organization public
 * key; unwrap the caller's wrapped org private key first, then use it. User
 * grants unwrap directly with the caller's personal private key.
 */
export function unwrapProjectVaultKeyFromGrant(
	grant: {
		wrapped_project_vault_key?: string
		wrapped_org_private_key?: string
		scope?: string
	},
	privateKey: Uint8Array,
): Uint8Array {
	const wrappedBytes = fromBase64(grant.wrapped_project_vault_key!)
	if (grant.scope === "org" && grant.wrapped_org_private_key) {
		const orgPrivateKey = unwrapWithPrivateKey(
			fromBase64(grant.wrapped_org_private_key),
			privateKey,
		)
		try {
			return unwrapWithPrivateKey(wrappedBytes, orgPrivateKey)
		} finally {
			orgPrivateKey.fill(0)
		}
	}
	return unwrapWithPrivateKey(wrappedBytes, privateKey)
}

/**
 * Fetch and unwrap the Project Vault Key from the user's key grant.
 *
 * Flow: GET /projects/{id}/key-grant → wrapped_project_vault_key
 *       → unwrap with personal (or org-derived) private key → plaintext Project Vault Key
 */
export function useProjectKey(projectId: string) {
	const crypto = useAuthStore((s) => s.crypto)

	return useQuery({
		queryKey: [...queryKeys.projects.detail(projectId), "key-grant"],
		queryFn: async ({ signal }) => {
			if (!crypto) throw new Error("Vault must be unlocked")

			const { data, error } = await api().GET("/projects/{projectID}/key-grant", {
				params: { path: { projectID: projectId } },
				signal,
			})
			if (error || !data) throw new Error("No key grant found")

			const plaintext = unwrapProjectVaultKeyFromGrant(data, crypto.privateKey)
			return new TextDecoder().decode(plaintext)
		},
		enabled: !!crypto && !!projectId,
		staleTime: Number.POSITIVE_INFINITY,
	})
}

/**
 * Derive the Project DEK for encrypting/decrypting secrets.
 *
 * Flow:
 *   1. Unwrap Project Vault Key from key grant (via user's private key)
 *   2. Fetch project_salt + wrapped_project_dek from /projects/{id}/crypto
 *   3. Argon2id(projectVaultKey + projectSalt) → Project KEK
 *   4. AES-256-GCM unwrap(wrapped_project_dek, Project KEK) → Project DEK
 */
export function useProjectDEK(projectId: string) {
	const crypto = useAuthStore((s) => s.crypto)

	return useQuery({
		queryKey: [...queryKeys.projects.detail(projectId), "dek"],
		queryFn: async ({ signal }) => {
			if (!crypto) throw new Error("Vault must be unlocked")

			// 1. Get project vault key from key grant
			const { data: grantData, error: grantErr } = await api().GET(
				"/projects/{projectID}/key-grant",
				{
					params: { path: { projectID: projectId } },
				},
			)
			if (grantErr || !grantData) throw new Error("No key grant found")

			const projectVaultKey = new TextDecoder().decode(
				unwrapProjectVaultKeyFromGrant(grantData, crypto.privateKey),
			)

			// 2. Get project crypto material (salt + wrapped DEK)
			const { data: cryptoData, error: cryptoErr } = await api().GET(
				"/projects/{projectID}/crypto",
				{
					params: { path: { projectID: projectId } },
					signal,
				},
			)
			if (cryptoErr || !cryptoData) throw new Error("Project crypto not found")

			const cm = cryptoData
			const projectSalt = fromBase64(cm.project_salt!)
			const wrappedDEK = fromBase64(cm.wrapped_project_dek!)

			// 3. Derive project KEK from project vault key + salt
			const { kek: projectKEK } = await deriveKeysAsync(projectVaultKey, projectSalt, "passphrase")

			// 4. Unwrap project DEK
			const { nonce, ciphertext } = unpack(wrappedDEK)
			const projectDEK = await unwrapKey(ciphertext, nonce, projectKEK)

			return projectDEK
		},
		enabled: !!crypto && !!projectId,
		staleTime: Number.POSITIVE_INFINITY,
	})
}

export interface KeyGrantMember {
	user_id: string
	email: string
	public_key: string // base64
	has_grant: boolean
}

/**
 * All org members for a project with their grant status and public keys.
 * Members without a vault (no public_key) are excluded by the server.
 */
export function listKeyGrantsQueryOptions(projectId: string) {
	return queryOptions({
		queryKey: [...queryKeys.projects.detail(projectId), "key-grants"],
		queryFn: async ({ signal }) => {
			const { data, error } = await api().GET("/projects/{projectID}/key-grants", {
				params: { path: { projectID: projectId } },
				signal,
			})
			if (error || !data) throw new Error("Failed to fetch key grants")
			return (data.members ?? []) as KeyGrantMember[]
		},
		staleTime: 30_000,
	})
}

/**
 * Batch-upsert key grants for org members who don't have project access yet.
 * Each grant is the Project Vault Key wrapped with that member's public key.
 */
export function useGrantAccess(projectId: string) {
	const qc = useQueryClient()
	return useMutation({
		mutationFn: async (grants: Array<{ user_id: string; wrapped_project_vault_key: string }>) => {
			const { error } = await api().POST("/projects/{projectID}/grants", {
				params: { path: { projectID: projectId } },
				body: { grants },
			})
			if (error)
				throw new Error((error as { message?: string }).message ?? "Failed to grant access")
		},
		onSuccess: async () => {
			await qc.invalidateQueries({
				queryKey: [...queryKeys.projects.detail(projectId), "key-grants"],
			})
		},
	})
}

export function projectStatsQueryOptions(projectId: string) {
	return queryOptions({
		queryKey: queryKeys.projects.stats(projectId),
		queryFn: async ({ signal }) => {
			const { data, error } = await api().GET("/projects/{projectID}/stats", {
				params: { path: { projectID: projectId } },
				signal,
			})
			if (error || !data) throw new Error("Failed to fetch project stats")
			return data
		},
		enabled: !!projectId,
		staleTime: 30_000,
	})
}
