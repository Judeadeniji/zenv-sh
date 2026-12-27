import { createFileRoute, Navigate, Outlet, redirect } from "@tanstack/react-router"
import { useRef } from "react"
import { useAuthStore } from "#/lib/stores/auth"
import {
	onboardingQueryOptions,
	onboardingStepPath,
} from "#/lib/queries/onboarding"
import { preferencesQueryOptions } from "#/lib/queries/preferences"
import { usePreferencesSync } from "#/lib/hooks/use-preferences-sync"
import { SidebarProvider, SidebarInset } from "#/components/ui/sidebar"
import { AppSidebar } from "#/components/app-sidebar"
import { AppHeader } from "#/components/app-header"

export const Route = createFileRoute("/_authed/_unlocked")({
	beforeLoad: async ({ context, location }) => {
		// Crypto check is CLIENT-ONLY — on the server we can't know if
		// the vault is unlocked (keys live in browser memory via Zustand).
		// This guards subsequent navigations; the component guards initial hydration.
		if (typeof window !== "undefined") {
			const { crypto } = useAuthStore.getState()
			if (!crypto) {
				throw redirect({
					to: "/unlock",
					search: { redirect: location.href },
				})
			}
		}

		// Onboarding guard is driven by the server-side onboarding state (not
		// org count) so every step is canonical and resumable.
		const state = await context.queryClient.ensureQueryData(onboardingQueryOptions())
		const canonical = onboardingStepPath(state.step)
		const isOnboardingPath =
			location.pathname === "/onboarding" || location.pathname.startsWith("/onboarding/")

		if (state.step === "done") {
			if (isOnboardingPath) throw redirect({ to: "/" })
		} else if (!isOnboardingPath) {
			throw redirect({ href: canonical })
		}

		// Prefetch preferences so they're ready for hydration.
		context.queryClient.ensureQueryData(preferencesQueryOptions).catch(() => {})
	},
	component: UnlockedLayout,
})

/**
 * Outer shell — only reads crypto from the store and location.
 * No queries, no side effects, so it's safe to render during hydration
 * before the vault is unlocked (it immediately redirects away).
 */
function UnlockedLayout() {
	const crypto = useAuthStore((s) => s.crypto)
	// Snapshot the full URL at mount time. useLocation() is reactive and would
	// update to "/unlock" mid-navigation, causing the redirect destination to
	// overwrite itself and produce /unlock?redirect=%2Funlock.
	const savedHref = useRef(
		typeof window !== "undefined"
			? `${window.location.pathname}${window.location.search}${window.location.hash}`
			: "/",
	)

	// Guards the initial page-load / hydration case.
	// beforeLoad only runs on navigations, not on SSR hydration.
	if (!crypto) {
		return <Navigate to="/unlock" search={{ redirect: savedHref.current }} />
	}

	return <UnlockedLayoutInner />
}

/**
 * Inner layout — only mounts when crypto is confirmed present.
 * All hooks and queries live here, safe from null-crypto renders.
 */
function UnlockedLayoutInner() {
	usePreferencesSync()

	return (
		<SidebarProvider>
			<AppSidebar />
			<SidebarInset>
				<AppHeader />
				<main className="flex-1 px-6 py-6">
					<Outlet />
				</main>
			</SidebarInset>
		</SidebarProvider>
	)
}
