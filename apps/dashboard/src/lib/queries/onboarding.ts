import { queryOptions, useMutation, useQueryClient } from "@tanstack/react-query"
import { api } from "#/lib/api-client"
import { queryKeys, mutationKeys } from "#/lib/keys"

export type OnboardingStep = "vault" | "invite" | "org" | "project" | "import" | "done"

export interface OnboardingState {
	step: OnboardingStep | string
	completed?: boolean
	org_id?: string
	pending_project_id?: string
	project_id?: string
	run_id?: string
	invitation_id?: string
	project_skipped?: boolean
	import_skipped?: boolean
	import_completed_at?: string
}

/** Canonical route for an onboarding step. `done` lands on `/`. */
export function onboardingStepPath(step: string | undefined | null): string {
	switch (step) {
		case "vault":
			return "/vault-setup"
		case "invite":
			return "/onboarding/invite"
		case "org":
			return "/onboarding/org"
		case "project":
			return "/onboarding/project"
		case "import":
			return "/onboarding/import"
		case "done":
		default:
			return "/"
	}
}

export function onboardingQueryOptions() {
	return queryOptions({
		queryKey: queryKeys.onboarding,
		queryFn: async ({ signal }) => {
			const { data, error } = await api().GET("/onboarding", {
				signal,
			})
			if (error || !data) {
				throw new Error(
					(error as { error?: string })?.error || "Failed to fetch onboarding state",
				)
			}
			return data as OnboardingState
		},
		staleTime: 30_000,
	})
}

export interface OnboardingPatchInput {
	invitation_id?: string
	org_id?: string
	pending_project_id?: string
	project_id?: string
	project_skipped?: boolean
	import_skipped?: boolean
	import_completed_at?: string
}

export async function patchOnboarding(
	patch: OnboardingPatchInput,
): Promise<OnboardingState> {
	const { data, error } = await api().PATCH("/onboarding", {
		body: patch,
	})
	if (error || !data) {
		throw new Error(
			(error as { error?: string })?.error || "Failed to update onboarding state",
		)
	}
	return data as OnboardingState
}

export function useUpdateOnboarding() {
	const qc = useQueryClient()

	return useMutation({
		mutationKey: mutationKeys.onboarding.patch,
		mutationFn: async (patch: OnboardingPatchInput) => patchOnboarding(patch),
		onSuccess: (state) => {
			qc.setQueryData(queryKeys.onboarding, state)
		},
	})
}
