import { useState } from "react"
import { createFileRoute, redirect, useNavigate } from "@tanstack/react-router"
import { z } from "zod"
import {
	CardBox,
	Card,
	CardHeader,
	CardTitle,
	CardDescription,
	CardContent,
} from "#/components/ui/card"
import { Alert, AlertDescription } from "#/components/ui/alert"
import { Spinner } from "#/components/ui/spinner"
import { NewVaultKeyForm } from "#/components/NewVaultKeyForm"
import { RecoveryKitModal } from "#/components/RecoveryKitModal"
import { useQuery, useQueryClient } from "@tanstack/react-query"
import { meQueryOptions, useSetupVault } from "#/lib/queries/auth"
import {
	prepareVaultSetup,
	VaultSetupConflictError,
	type PreparedVaultSetup,
} from "#/lib/queries/auth"
import { generateRecoveryEntropy, entropyToWords } from "#/lib/recovery"
import { storageKeys, queryKeys } from "#/lib/keys"
import { safeRedirectPath } from "#/lib/redirect"
import { AlertCircle, Lock } from "lucide-react"
import { toast } from "sonner"
import type { KeyType } from "@zenv-sh/amnesia"

const vaultSetupSearchSchema = z.object({
	invite: z.string().optional(),
	redirect: z.string().optional(),
})

export const Route = createFileRoute("/_authed/vault-setup")({
	validateSearch: vaultSetupSearchSchema,
	beforeLoad: async ({ context, location }) => {
		const me = await context.queryClient.fetchQuery(meQueryOptions).catch(() => null)
		if (!me || !me.vault_setup_complete) return

		const search = location.search as Record<string, unknown>
		const invite = typeof search.invite === "string" ? search.invite : undefined
		const redirectTarget = safeRedirectPath(
			typeof search.redirect === "string" ? search.redirect : undefined,
			"/",
			["/vault-setup", "/unlock", "/login", "/signup"],
		)

		const destination = invite ? `/join/${encodeURIComponent(invite)}` : redirectTarget

		if (me.vault_unlocked) {
			throw redirect({ href: destination })
		}

		throw redirect({
			to: "/unlock",
			search: { redirect: destination },
		})
	},
	component: VaultSetupPage,
})

type Step = "key-input" | "deriving" | "recovery-gate"

function VaultSetupPage() {
	const navigate = useNavigate()
	const qc = useQueryClient()
	const { data: me } = useQuery(meQueryOptions)
	const setupVault = useSetupVault()

	const { invite, redirect } = Route.useSearch()

	const [step, setStep] = useState<Step>("key-input")
	const [prepared, setPrepared] = useState<PreparedVaultSetup | null>(null)
	const [mnemonic, setMnemonic] = useState("")
	const [setupError, setSetupError] = useState<string | null>(null)
	const [submitting, setSubmitting] = useState(false)

	const handleKeySubmit = async (vaultKey: string, keyType: KeyType) => {
		setSetupError(null)
		setStep("deriving")

		const entropy = generateRecoveryEntropy()
		const mnemonicWords = entropyToWords(entropy)

		try {
			const preparedSetup = await prepareVaultSetup({
				vaultKey,
				keyType,
				recoveryKey: entropy,
			})
			setPrepared(preparedSetup)
			setMnemonic(mnemonicWords)
			setStep("recovery-gate")
		} catch (err) {
			setSetupError(err instanceof Error ? err.message : "Failed to prepare vault setup")
			setStep("key-input")
		}
	}

	const handleRecoveryConfirm = async () => {
		if (!prepared) return

		setSetupError(null)
		setSubmitting(true)
		try {
			await setupVault.mutateAsync(prepared)
			setMnemonic("")
			setPrepared(null)

			const storedInvite =
				invite ??
				(typeof sessionStorage !== "undefined"
					? sessionStorage.getItem(storageKeys.inviteToken) ?? undefined
					: undefined)

			if (storedInvite) {
				try {
					sessionStorage.removeItem(storageKeys.inviteToken)
				} catch {
					// ignore
				}
				navigate({ to: "/join/$token", params: { token: storedInvite } })
				return
			}

			const destination = safeRedirectPath(redirect, "/", [
				"/vault-setup",
				"/unlock",
				"/login",
				"/signup",
			])
			navigate({ href: destination })
		} catch (err) {
			if (err instanceof VaultSetupConflictError) {
				qc.removeQueries({ queryKey: queryKeys.auth.me })
				toast.error(
					"Vault is already set up for this account. Unlock your existing vault instead.",
				)
				const destination = invite
					? `/join/${encodeURIComponent(invite)}`
					: safeRedirectPath(redirect, "/", [
							"/vault-setup",
							"/unlock",
							"/login",
							"/signup",
						])
				navigate({ to: "/unlock", search: { redirect: destination } })
				return
			}
			setSetupError(err instanceof Error ? err.message : "Vault setup failed")
		} finally {
			setSubmitting(false)
		}
	}

	const handleRecoveryDisable = () => {
		// Not supported in the resumable flow — keep the kit required.
	}

	if (step === "deriving") {
		return (
			<div className="flex min-h-screen items-center justify-center px-4">
				<div className="flex flex-col items-center gap-4 text-center">
					<Spinner size="lg" />
					<div>
						<p className="text-sm font-medium">Setting up your vault</p>
						<p className="mt-1 text-xs text-muted-foreground">
							Running Argon2id key derivation — this may take a few seconds
						</p>
					</div>
				</div>
			</div>
		)
	}

	if (step === "recovery-gate") {
		return (
			<RecoveryKitModal
				email={me?.email ?? ""}
				mnemonic={mnemonic}
				onConfirm={handleRecoveryConfirm}
				onDisableRecovery={handleRecoveryDisable}
				isLoading={submitting}
				error={setupError}
			/>
		)
	}

	return (
		<div className="flex min-h-screen flex-col bg-background">
			<div className="flex flex-1 items-center justify-center px-4 py-8">
				<div className="w-full max-w-100">
					<CardBox>
						<Card className="p-0">
							<CardHeader className="px-6 pt-6 text-center">
								<div className="mx-auto mb-2 flex h-8 w-8 items-center justify-center rounded-lg bg-primary text-primary-foreground">
									<Lock className="size-4" />
								</div>
								<CardTitle>Create your Vault Key</CardTitle>
								<CardDescription className="text-xs">
									This key encrypts your secrets. It never leaves your device.
								</CardDescription>
							</CardHeader>

							<CardContent className="px-6 pt-4 pb-6">
								{setupError && (
									<Alert variant="danger" className="mb-4">
										<AlertCircle />
										<AlertDescription>{setupError}</AlertDescription>
									</Alert>
								)}

								<NewVaultKeyForm
									onSubmit={handleKeySubmit}
									isLoading={false}
									loadingText="Deriving keys..."
									submitLabel="Create Vault"
								/>
							</CardContent>

							<div className="border-t border-border bg-muted/30 px-6 py-3 text-center text-xs text-muted-foreground">
								zEnv never sees your Vault Key. If you forget it, you'll need your Recovery Kit.
							</div>
						</Card>
					</CardBox>
				</div>
			</div>

			<footer className="flex items-center justify-between px-6 py-4 text-xs text-muted-foreground">
				<span>&copy; {new Date().getFullYear()} zEnv</span>
				<div className="flex items-center gap-1">
					<a href="/support" className="hover:text-foreground">
						Support
					</a>
					<span>&middot;</span>
					<a href="/privacy" className="hover:text-foreground">
						Privacy
					</a>
					<span>&middot;</span>
					<a href="/terms" className="hover:text-foreground">
						Terms
					</a>
				</div>
			</footer>
		</div>
	)
}
