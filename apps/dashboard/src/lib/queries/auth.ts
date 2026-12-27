import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query"
import {
	encrypt,
	decrypt,
	wrapKey,
	unwrapKey,
	hashAuthKey,
	generateKeypair,
	generateKey,
	generateSalt,
	type KeyType,
} from "@zenv-sh/amnesia"
import { deriveKeysAsync } from "#/lib/derive-keys"
import { api } from "#/lib/api-client"
import { useAuthStore } from "#/lib/stores/auth"
import { wrapDekForRecovery } from "#/lib/recovery"
import { toBase64, fromBase64, pack, unpack } from "#/lib/encoding"
import { queryKeys, mutationKeys } from "#/lib/keys"

// ── Queries ──

export const meQueryOptions = queryOptions({
	queryKey: queryKeys.auth.me,
	queryFn: async () => {
		const { data, error } = await api().GET("/auth/me")
		if (error || !data) throw new Error(error.error || "Failed to fetch auth state")
		return data
	},
	staleTime: 30_000,
})

export class VaultSetupConflictError extends Error {
	readonly status = 409
	constructor(message: string) {
		super(message)
		this.name = "VaultSetupConflictError"
	}
}

// ── Vault Setup ──

export interface VaultSetupPayload {
	vault_key_type: KeyType
	salt: string
	auth_key_hash: string
	wrapped_dek: string
	public_key: string
	wrapped_private_key: string
	recovery_wrapped_dek?: string
}

export interface VaultSetupCrypto {
	kek: Uint8Array
	dek: Uint8Array
	publicKey: Uint8Array
	privateKey: Uint8Array
}

export interface PreparedVaultSetup {
	payload: VaultSetupPayload
	crypto: VaultSetupCrypto
}

/**
 * Generate all vault crypto material and derive keys **once**.
 *
 * The returned payload can be retried as-is after a network failure without
 * re-running Argon2id or rotating key material. The recovery kit is shown
 * before this payload is submitted, so a retry always matches the kit the user
 * saved.
 */
export async function prepareVaultSetup({
	vaultKey,
	keyType,
	recoveryKey,
}: {
	vaultKey: string
	keyType: KeyType
	recoveryKey?: Uint8Array
}): Promise<PreparedVaultSetup> {
	const salt = generateSalt()
	const dek = generateKey()
	const { publicKey, privateKey } = generateKeypair()
	const { kek, authKey } = await deriveKeysAsync(vaultKey, salt, keyType)
	const authKeyHash = await hashAuthKey(authKey)

	const { ciphertext: wdCt, nonce: wdNonce } = await wrapKey(dek, kek)
	const wrappedDEK = pack(wdNonce, wdCt)

	const { ciphertext: wpCt, nonce: wpNonce } = await encrypt(privateKey, dek)
	const wrappedPrivateKey = pack(wpNonce, wpCt)

	const payload: VaultSetupPayload = {
		vault_key_type: keyType,
		salt: toBase64(salt),
		auth_key_hash: toBase64(authKeyHash),
		wrapped_dek: toBase64(wrappedDEK),
		public_key: toBase64(publicKey),
		wrapped_private_key: toBase64(wrappedPrivateKey),
	}

	if (recoveryKey) {
		const recoveryBlob = await wrapDekForRecovery(dek, recoveryKey)
		payload.recovery_wrapped_dek = toBase64(recoveryBlob)
	}

	return {
		payload,
		crypto: { kek, dek, publicKey, privateKey },
	}
}

// ── Mutations ──

/**
 * Submit a previously prepared vault setup payload. Retries must pass the same
 * `PreparedVaultSetup` object; the backend treats a matching auth key proof as
 * an idempotent retry and re-unlocks the session.
 */
export function useSetupVault() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.auth.setupVault,
		mutationFn: async (prepared: PreparedVaultSetup) => {
			const { error, response } = await api().POST("/auth/setup-vault", {
				body: prepared.payload,
			})
			if (response.status === 409) {
				throw new VaultSetupConflictError(
					"Vault is already set up for this account with a different key. Unlock your existing vault instead.",
				)
			}
			if (error || !response.ok) {
				throw new Error(
					(error as { error?: string })?.error ||
						`Vault setup failed (HTTP ${response.status})`,
				)
			}
			return prepared
		},
		onSuccess: ({ crypto }) => {
			useAuthStore.getState().setCrypto(crypto)
			// `me` changed (vault_setup_complete + vault_unlocked). Drop the
			// cached copy so route guards fetch the fresh state on navigation.
			qc.removeQueries({ queryKey: queryKeys.auth.me })
		},
	})
}

export function useUnlockVault() {
	const qc = useQueryClient()
	return useMutation({
		mutationKey: mutationKeys.auth.unlockVault,
		mutationFn: async ({
			vaultKey,
			salt: saltB64,
			keyType,
		}: {
			vaultKey: string
			salt: string
			keyType: KeyType
		}) => {
			const salt = fromBase64(saltB64)
			const { kek, authKey } = await deriveKeysAsync(vaultKey, salt, keyType)
			const authKeyHash = await hashAuthKey(authKey)

			const { data, error } = await api().POST("/auth/unlock", {
				body: { auth_key_hash: toBase64(authKeyHash) },
			})
			if (error || !data) throw new Error(error.error || "Wrong Vault Key")

			const wd = unpack(fromBase64(data.wrapped_dek!))
			const dek = await unwrapKey(wd.ciphertext, wd.nonce, kek)

			const wp = unpack(fromBase64(data.wrapped_private_key!))
			const privateKey = await decrypt(wp.ciphertext, wp.nonce, dek)

			const publicKey = fromBase64(data.public_key!)

			return { kek, dek, publicKey, privateKey }
		},
		onSuccess: (crypto) => {
			useAuthStore.getState().setCrypto(crypto)
			void qc.invalidateQueries({ queryKey: queryKeys.auth.me })
		},
	})
}
