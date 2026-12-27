import { createFileRoute, Outlet, redirect } from "@tanstack/react-router"
import { onboardingQueryOptions, onboardingStepPath } from "#/lib/queries/onboarding"

export const Route = createFileRoute("/_authed/_unlocked/onboarding")({
	beforeLoad: async ({ context, location }) => {
		const state = await context.queryClient.ensureQueryData(onboardingQueryOptions())
		const canonicalPath = onboardingStepPath(state.step)
		const pathname = location.pathname.replace(/\/+$/, "") || "/"

		if (canonicalPath !== pathname) {
			throw redirect({ href: canonicalPath })
		}
	},
	component: () => <Outlet />,
})
