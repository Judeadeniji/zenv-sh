import { describe, expect, it } from "vitest"
import {
	generateKey,
	generateKeypair,
	wrapWithPublicKey,
} from "@zenv-sh/amnesia"
import { toBase64 } from "#/lib/encoding"
import { unwrapProjectVaultKeyFromGrant } from "#/lib/queries/projects"

describe("unwrapProjectVaultKeyFromGrant", () => {
	it("unwraps a user-scoped grant with the member private key", () => {
		const member = generateKeypair()
		const projectVaultKey = generateKey()
		const grant = {
			wrapped_project_vault_key: toBase64(wrapWithPublicKey(projectVaultKey, member.publicKey)),
		}

		expect(unwrapProjectVaultKeyFromGrant(grant, member.privateKey)).toEqual(projectVaultKey)
	})

	it("unwraps an org-scoped grant through the member's wrapped org private key", () => {
		const member = generateKeypair()
		const org = generateKeypair()
		const projectVaultKey = generateKey()
		const grant = {
			scope: "org",
			wrapped_project_vault_key: toBase64(wrapWithPublicKey(projectVaultKey, org.publicKey)),
			wrapped_org_private_key: toBase64(wrapWithPublicKey(org.privateKey, member.publicKey)),
		}

		expect(unwrapProjectVaultKeyFromGrant(grant, member.privateKey)).toEqual(projectVaultKey)
	})
})
