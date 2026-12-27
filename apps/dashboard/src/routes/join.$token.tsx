import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { createFileRoute, Link, redirect, useNavigate, useParams } from "@tanstack/react-router"
import { z } from "zod"
import { AlertCircle, UserPlus } from "lucide-react"
import { toast } from "sonner"
import { Alert, AlertDescription } from "#/components/ui/alert"
import { Button } from "#/components/ui/button"
import {
	Card,
	CardBox,
	CardContent,
	CardDescription,
	CardHeader,
	CardTitle,
} from "#/components/ui/card"
import { Spinner } from "#/components/ui/spinner"
import { authClient } from "#/lib/auth-client"
import { meQueryOptions } from "#/lib/queries/auth"
import {
	onboardingQueryOptions,
	onboardingStepPath,
	patchOnboarding,
} from "#/lib/queries/onboarding"
import { mutationKeys, queryKeys, storageKeys } from "#/lib/keys"
import { safeRedirectPath } from "#/lib/redirect"

const searchSchema = z.object({
	redirect: z.string().optional(),
})

export const Route = createFileRoute("/join/$token")({
	validateSearch: searchSchema,
	beforeLoad: async ({ context, params }) => {
		const token = params.token
		const me = await context.queryClient.fetchQuery(meQueryOptions).catch(() => null)
		if (!me) {
			throw redirect({
				to: "/signup",
				search: { invite: token },
			})
		}

		const state = await context.queryClient.ensureQueryData(onboardingQueryOptions())
		if (!state.completed && state.step !== "done") {
			// Non-completed users record the invitation and resume the
			// canonical onboarding step. The invitation is accepted later on
			// the dedicated onboarding invite step.
			try {
				const next = await patchOnboarding({ invitation_id: token })
				context.queryClient.setQueryData(queryKeys.onboarding, next)
				const canonical = onboardingStepPath(next.step)
				const target =
					canonical === "/vault-setup"
						? "/vault-setup"
						: canonical
				throw redirect({
					to: target,
					...(canonical === "/vault-setup" ? { search: { invite: token } } : {}),
				})
			} catch {
				// Fall through to the page if the PATCH fails.
			}
		}
	},
	component: JoinPage,
})

function JoinPage() {
	const { token } = useParams({ from: "/join/$token" })
	const navigate = useNavigate()
	const qc = useQueryClient()
	const { redirect: redirectTo } = Route.useSearch()

	const { data: state } = useQuery(onboardingQueryOptions())
	const isCompleted = !!state?.completed || state?.step === "done"

	const accept = useMutation({
		mutationKey: mutationKeys.invite.accept,
		mutationFn: async () => {
			if (isCompleted) {
				const result = await authClient.organization.acceptInvitation({
					invitationId: token,
				})
				if (result.error) {
					throw new Error(result.error.message ?? "Failed to accept invitation")
				}
				return result.data
			}

			// For non-completed users, the route loader already recorded the
			// invitation and advanced onboarding; this button is a fallback
			// that re-runs the same PATCH and proceeds to the invite step.
			const next = await patchOnboarding({ invitation_id: token })
			qc.setQueryData(queryKeys.onboarding, next)
			return { onboarding: next }
		},
		onSuccess: async (data) => {
			try {
				sessionStorage.removeItem(storageKeys.inviteToken)
			} catch {
				// ignore
			}

			if (isCompleted) {
				const invitation = (data as { invitation?: { organizationId?: string } })?.invitation
				const member = (data as { member?: { organizationId?: string } })?.member
				const orgId = invitation?.organizationId ?? member?.organizationId

				await Promise.all([
					qc.invalidateQueries({ queryKey: queryKeys.orgs.all }),
					qc.invalidateQueries({ queryKey: queryKeys.auth.me }),
				])
				toast.success(
					"Joined the organization. An admin needs to distribute the organization key before you can open org-scoped projects.",
				)
				if (orgId) {
					navigate({ to: "/orgs/$orgId", params: { orgId } })
				} else {
					navigate({ href: safeRedirectPath(redirectTo, "/", ["/join"]) })
				}
				return
			}

			const next = (data as { onboarding?: { step?: string } })?.onboarding
			const step = next?.step ?? state?.step
			navigate({ href: onboardingStepPath(step) })
		},
		onError: (err) => {
			toast.error(err instanceof Error ? err.message : "Failed to accept invitation")
		},
	})

	return (
		<div className="flex min-h-screen flex-col bg-background">
			<div className="flex flex-1 items-center justify-center px-4 py-8">
				<div className="w-full max-w-100">
					<CardBox>
						<Card className="p-0">
							<CardHeader className="px-6 pt-6 text-center">
								<div className="mx-auto mb-2 flex h-8 w-8 items-center justify-center rounded-lg bg-primary text-primary-foreground">
									<UserPlus className="size-4" />
								</div>
								<CardTitle>Join an organization</CardTitle>
								<CardDescription className="text-xs">
									You've been invited to join a team on zEnv.
								</CardDescription>
							</CardHeader>

							<CardContent className="px-6 pt-4 pb-6">
								{accept.error && (
									<Alert variant="danger" className="mb-4">
										<AlertCircle />
										<AlertDescription>{accept.error.message}</AlertDescription>
									</Alert>
								)}

								{accept.isPending ? (
									<div className="flex flex-col items-center gap-3 py-4">
										<Spinner size="md" />
										<p className="text-sm text-muted-foreground">Accepting invitation...</p>
									</div>
								) : (
									<Button variant="solid" onClick={() => accept.mutate()} className="w-full">
										{isCompleted ? "Accept invitation" : "Continue"}
									</Button>
								)}
							</CardContent>

							<div className="border-t border-border bg-muted/30 px-6 py-3 text-center text-xs text-muted-foreground">
								<Link to="/login" className="font-medium text-primary hover:underline">
									Back to sign in
								</Link>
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
