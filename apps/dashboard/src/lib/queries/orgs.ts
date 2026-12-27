import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query"
import { generateKeypair, unwrapWithPrivateKey, wrapWithPublicKey } from "@zenv-sh/amnesia"
import type { $InferEnumInput } from "better-auth"
import slugify from "slug"
import { api } from "#/lib/api-client"
import { fromBase64, toBase64 } from "#/lib/encoding"
import { mutationKeys, queryKeys } from "#/lib/keys"
import { useAuthStore } from "#/lib/stores/auth"
import { authClient } from "../auth-client"

export interface OrgKeypair {
	public_key: string // base64
	has_grant: boolean
}

export interface OrgKeyGrantMember {
	user_id: string
	email: string
	public_key: string // base64
	has_grant: boolean
}

export function orgsQueryOptions(opts?: {
	page?: number
	per_page?: number
	sort_by?: string
	sort_dir?: "asc" | "desc"
	search?: string
}) {
	return queryOptions({
		queryKey: queryKeys.orgs.list(opts),
		queryFn: async ({ signal }) => {
			const { data, error } = await authClient.organization.list({
				query: opts,
				fetchOptions: { signal },
			})
			if (error || !data) throw new Error(error.message || "Failed to fetch organizations")
			return data
		},
		staleTime: 30_000,
	})
}

export function orgQueryOptions(orgId: string) {
	return queryOptions({
		queryKey: queryKeys.orgs.detail(orgId),
		queryFn: async ({ signal }) => {
			const { data, error } = await authClient.organization.getFullOrganization({
				query: { organizationId: orgId, membersLimit: 0 },
				fetchOptions: { signal },
			})
			if (error || !data) throw new Error(error.message || "Failed to fetch organization")
			return data
		},
		staleTime: 30_000,
	})
}

export function orgMembersQueryOptions(
	orgId: string,
	opts?: {
		limit?: string | number
		offset?: string | number
		sortBy?: string
		sortDir?: "asc" | "desc"
		filterField?: string
		filterValue?: string
		filterOperator?: $InferEnumInput<{
			eq: "eq"
			ne: "ne"
			gt: "gt"
			gte: "gte"
			lt: "lt"
			lte: "lte"
			in: "in"
			not_in: "not_in"
			contains: "contains"
			starts_with: "starts_with"
			ends_with: "ends_with"
		}>
	},
) {
	return queryOptions({
		queryKey: queryKeys.orgs.members(orgId, opts),
		queryFn: async ({ signal }) => {
			const { data, error } = await authClient.organization.listMembers({
				query: { organizationId: orgId, ...opts },
				fetchOptions: { signal },
			})
			if (error || !data) throw new Error(error.message || "Failed to fetch members")
			return data
		},
		staleTime: 30_000,
	})
}

export function orgInvitationQueries(orgId: string) {
	return queryOptions({
		queryKey: queryKeys.orgs.invitations(orgId),
		queryFn: async ({ signal }) => {
			const data = await authClient.organization.listInvitations({
				query: { organizationId: orgId },
				fetchOptions: { signal, throw: true },
			})

			return data
		},
	})
}

export function orgKeypairQueryOptions(orgId: string) {
	return queryOptions({
		queryKey: queryKeys.orgs.keypair(orgId),
		queryFn: async ({ signal }) => {
			const { data, error, response } = await api().GET("/orgs/{orgID}/keypair", {
				params: { path: { orgID: orgId } },
				signal,
			})
			if (response.status === 404) return null
			if (error || !data) {
				throw new Error(
					(error as { error?: string })?.error || "Failed to fetch organization keypair",
				)
			}
			return data as OrgKeypair
		},
		enabled: !!orgId,
		staleTime: 30_000,
	})
}

export function orgKeyGrantsQueryOptions(orgId: string) {
	return queryOptions({
		queryKey: queryKeys.orgs.keyGrants(orgId),
		queryFn: async ({ signal }) => {
			const { data, error } = await api().GET("/orgs/{orgID}/key-grants", {
				params: { path: { orgID: orgId } },
				signal,
			})
			if (error || !data) {
				throw new Error(
					(error as { error?: string })?.error || "Failed to fetch organization key grants",
				)
			}
			return (data.members ?? []) as OrgKeyGrantMember[]
		},
		enabled: !!orgId,
		staleTime: 30_000,
	})
}

interface OrgKeypairUpload {
	public_key: string
	wrapped_org_private_key: string
}

function readOrgMetadata(metadata: unknown): Record<string, unknown> {
	if (metadata && typeof metadata === "object") return metadata as Record<string, unknown>
	if (typeof metadata === "string") {
		try {
			const parsed: unknown = JSON.parse(metadata)
			if (parsed && typeof parsed === "object") return parsed as Record<string, unknown>
		} catch {
			// Ignore malformed metadata — treat as absent.
		}
	}
	return {}
}

/** Find an organization created by a prior attempt of this onboarding run. */
async function findOrgByRunId(runId: string) {
	const { data, error } = await authClient.organization.list()
	if (error || !data) {
		throw new Error(error?.message || "Failed to check existing organizations")
	}
	return data.find((org) => {
		const metadata = readOrgMetadata(org.metadata)
		return metadata["__zenv-org"] === true && metadata["run_id"] === runId
	})
}

/**
 * Ensure an organization has a client-generated keypair uploaded.
 *
 * GET is checked first so retries are idempotent: if a prior attempt already
 * uploaded the keypair we leave it alone; if the keypair is missing (404) we
 * upload the supplied material or generate a fresh pair. A 409 on upload means
 * a concurrent request won the race, which is also treated as success.
 */
async function ensureOrgKeypair(
	orgId: string,
	existingMaterial?: OrgKeypairUpload,
): Promise<OrgKeypair> {
	const { crypto } = useAuthStore.getState()
	if (!crypto) throw new Error("Vault must be unlocked")

	const {
		data: existing,
		error: getErr,
		response: getResponse,
	} = await api().GET("/orgs/{orgID}/keypair", { params: { path: { orgID: orgId } } })
	if (getResponse.ok && existing?.public_key) {
		return { public_key: existing.public_key, has_grant: !!existing.has_grant }
	}
	if (getResponse.status !== 404) {
		throw new Error(
			(getErr as { error?: string })?.error ||
				`Failed to check organization keypair (HTTP ${getResponse.status})`,
		)
	}

	let material = existingMaterial
	if (!material) {
		const { publicKey, privateKey } = generateKeypair()
		const wrappedOrgPrivateKey = wrapWithPublicKey(privateKey, crypto.publicKey)
		privateKey.fill(0)
		material = {
			public_key: toBase64(publicKey),
			wrapped_org_private_key: toBase64(wrappedOrgPrivateKey),
		}
	}

	const {
		data,
		error: createErr,
		response: createResponse,
	} = await api().POST("/orgs/{orgID}/keypair", {
		params: { path: { orgID: orgId } },
		body: material,
	})
	if (createResponse.status === 409) {
		return { public_key: material.public_key, has_grant: true }
	}
	if (createErr || !createResponse.ok || !data) {
		throw new Error(
			(createErr as { error?: string })?.error ||
				`Failed to initialize organization keypair (HTTP ${createResponse.status})`,
		)
	}
	return data as OrgKeypair
}

export function useCreateOrg() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.orgs.create,
		mutationFn: async ({ name, runId }: { name: string; runId?: string }) => {
			const { crypto } = useAuthStore.getState()
			if (!crypto) throw new Error("Vault must be unlocked")

			// Reconcile a previous attempt for this onboarding run. The org may
			// exist even if the create response was lost; finish its keypair if
			// needed instead of creating a duplicate organization.
			if (runId) {
				const existing = await findOrgByRunId(runId)
				if (existing) {
					await ensureOrgKeypair(existing.id)
					return existing
				}
			}

			// Generate the organization keypair client-side before creating the
			// organization; only the public key and the creator's wrapped private
			// key are uploaded.
			const { publicKey, privateKey } = generateKeypair()
			const wrappedOrgPrivateKey = wrapWithPublicKey(privateKey, crypto.publicKey)
			privateKey.fill(0)
			const publicKeyB64 = toBase64(publicKey)
			const wrappedOrgPrivateKeyB64 = toBase64(wrappedOrgPrivateKey)

			const metadata: Record<string, unknown> = {
				"__zenv-org": true,
			}
			if (runId) metadata.run_id = runId

			const { data, error } = await authClient.organization.create({
				name,
				slug: slugify(name),
				metadata,
			})
			if (error || !data) throw new Error(error?.message || "Failed to create organization")

			let keypairFailure: string | null = null
			try {
				await ensureOrgKeypair(data.id, {
					public_key: publicKeyB64,
					wrapped_org_private_key: wrappedOrgPrivateKeyB64,
				})
			} catch (err) {
				keypairFailure =
					err instanceof Error ? err.message : "Failed to initialize organization keypair"
			}

			if (keypairFailure) {
				// The organization was created before the client could upload its
				// key material. Roll it back so a failure never leaves an orphaned
				// organization without an organization keypair.
				let rollbackFailure: string | null = null
				try {
					const { error: rollbackErr } = await authClient.organization.delete({
						organizationId: data.id,
					})
					if (rollbackErr) rollbackFailure = rollbackErr.message || "unknown error"
				} catch (err) {
					rollbackFailure = err instanceof Error ? err.message : "unknown error"
				}
				await qc.invalidateQueries({ queryKey: queryKeys.orgs.all })
				if (rollbackFailure) {
					throw new Error(
						`${keypairFailure}. The organization was created but could not be rolled back: ${rollbackFailure}`,
					)
				}
				throw new Error(keypairFailure)
			}

			return data
		},
		onSuccess: async () => {
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.all })
		},
	})
}

/**
 * Ensure an organization has a keypair. Existing organizations created before
 * client-side org keys can initialize one; returns null when a keypair already exists.
 */
export function useEnsureOrgKeypair() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.orgs.createKeypair,
		mutationFn: async ({ orgId }: { orgId: string }) => {
			const result = await ensureOrgKeypair(orgId)
			return result
		},
		onSuccess: async (_, { orgId }) => {
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.keypair(orgId) })
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.keyGrants(orgId) })
		},
	})
}

/**
 * Distribute the organization private key to members who do not have a wrapped
 * copy yet. The private key is unwrapped briefly in memory with the caller's
 * personal private key and re-wrapped for each target member's public key.
 */
export function useDistributeOrgKey() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.orgs.distributeKey,
		mutationFn: async ({ orgId }: { orgId: string }) => {
			const { crypto } = useAuthStore.getState()
			if (!crypto) throw new Error("Vault must be unlocked")

			const { data: ownGrant, error: grantErr } = await api().GET("/orgs/{orgID}/key-grant", {
				params: { path: { orgID: orgId } },
			})
			if (grantErr || !ownGrant?.wrapped_org_private_key) {
				throw new Error(
					(grantErr as { error?: string })?.error || "You do not have an organization key grant",
				)
			}

			const { data: listData, error: listErr } = await api().GET("/orgs/{orgID}/key-grants", {
				params: { path: { orgID: orgId } },
			})
			if (listErr || !listData) {
				throw new Error(
					(listErr as { error?: string })?.error || "Failed to fetch organization key grants",
				)
			}

			const targets = (listData.members ?? []).filter(
				(m) => !m.has_grant && m.public_key && m.user_id,
			)
			if (targets.length === 0) return { granted: 0 }

			const orgPrivateKey = unwrapWithPrivateKey(
				fromBase64(ownGrant.wrapped_org_private_key),
				crypto.privateKey,
			)
			try {
				const grants = targets.map((member) => ({
					user_id: member.user_id!,
					wrapped_org_private_key: toBase64(
						wrapWithPublicKey(orgPrivateKey, fromBase64(member.public_key!)),
					),
				}))

				const { error } = await api().POST("/orgs/{orgID}/key-grants", {
					params: { path: { orgID: orgId } },
					body: { grants },
				})
				if (error) {
					throw new Error(
						(error as { error?: string })?.error || "Failed to distribute organization key",
					)
				}
				return { granted: grants.length }
			} finally {
				orgPrivateKey.fill(0)
			}
		},
		onSuccess: async (_, { orgId }) => {
			await Promise.all([
				qc.invalidateQueries({ queryKey: queryKeys.orgs.keypair(orgId) }),
				qc.invalidateQueries({ queryKey: queryKeys.orgs.keyGrants(orgId) }),
				qc.invalidateQueries({ queryKey: ["project"] }),
			])
		},
	})
}

export function useRemoveMember() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.orgs.removeMember,
		mutationFn: async ({ orgId, memberId }: { orgId: string; memberId: string }) => {
			const { error } = await authClient.organization.removeMember({
				memberIdOrEmail: memberId,
				organizationId: orgId,
			})
			if (error) throw new Error(error.message || "Failed to remove member")
		},
		onSuccess: async (_, { orgId }) => {
			// Prefix matching queryKeys.orgs.all covers the list and details
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.all })
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.members(orgId) })
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.keyGrants(orgId) })
			await qc.invalidateQueries({ queryKey: ["project"] })
		},
	})
}

export function useCancelInvitation() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.orgs.cancelInvitation,
		mutationFn: async ({ invitationId }: { orgId: string; invitationId: string }) => {
			const { error } = await authClient.organization.cancelInvitation({
				invitationId,
			})
			if (error) throw new Error(error.message || "Failed to cancel invitation")
		},
		onSuccess: async (_, { orgId }) => {
			await qc.invalidateQueries({ queryKey: queryKeys.orgs.invitations(orgId) })
		},
	})
}
