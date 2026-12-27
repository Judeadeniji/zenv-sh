import { createFileRoute, redirect } from "@tanstack/react-router"
import { onboardingQueryOptions, onboardingStepPath } from "#/lib/queries/onboarding"
import { orgsQueryOptions } from "#/lib/queries/orgs"

export const Route = createFileRoute("/_authed/_unlocked/")({
	beforeLoad: async ({ context }) => {
		const [state, orgs] = await Promise.all([
			context.queryClient.ensureQueryData(onboardingQueryOptions()),
			context.queryClient.ensureQueryData(orgsQueryOptions()),
		])
		if (state.step !== "done") {
			throw redirect({ href: onboardingStepPath(state.step) })
		}

		// Prefer the organization recorded during onboarding (e.g. an invited
		// org) over whatever happens to sort first in the org list.
		const target = orgs.find((org) => org.id === state.org_id) ?? orgs[0]
		if (target) {
			throw redirect({
				to: "/orgs/$orgId",
				params: { orgId: target.id },
			})
		}
	},
	component: NoOrganizationFallback,
})

function NoOrganizationFallback() {
	return (
		<div className="flex min-h-[40vh] flex-col items-center justify-center gap-2 text-center">
			<p className="text-sm font-medium">You're not a member of any organization</p>
			<p className="text-xs text-muted-foreground">
				Ask an organization admin for an invite link to get started.
			</p>
		</div>
	)
}
