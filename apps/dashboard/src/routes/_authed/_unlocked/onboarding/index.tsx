import { createFileRoute, Navigate } from "@tanstack/react-router"
import { useQuery } from "@tanstack/react-query"
import { Spinner } from "#/components/ui/spinner"
import { onboardingQueryOptions, onboardingStepPath } from "#/lib/queries/onboarding"

/**
 * `/onboarding` has no UI of its own; the layout redirects to the canonical
 * step. Keeping this route around makes the base path addressable/bookmarkable
 * and gives the layout's beforeLoad a chance to resolve the current step.
 */
export const Route = createFileRoute("/_authed/_unlocked/onboarding/")({
	component: OnboardingIndex,
})

function OnboardingIndex() {
	const { data: state } = useQuery(onboardingQueryOptions())

	if (!state) {
		return (
			<div className="flex min-h-[40vh] items-center justify-center">
				<Spinner />
			</div>
		)
	}

	return <Navigate to={onboardingStepPath(state.step)} />
}
