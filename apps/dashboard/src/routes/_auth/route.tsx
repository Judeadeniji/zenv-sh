import { Outlet, createFileRoute, redirect } from "@tanstack/react-router"
import { meQueryOptions } from "#/lib/queries/auth"
import { getRedirectParam, safeRedirectPath } from "#/lib/redirect"

export const Route = createFileRoute("/_auth")({
	beforeLoad: async ({ context, location }) => {
		// Session + vault state check — works on both server and client
		// because meQueryOptions uses the isomorphic API client
		const me = await context.queryClient.fetchQuery(meQueryOptions).catch(() => undefined)

		// Unauthenticated users are allowed on /login and /signup.
		if (!me) return

		const search = location.search as Record<string, unknown>
		const inviteFromSearch =
			typeof search.invite === "string" ? search.invite : undefined
		const destFromSearch = getRedirectParam(search)
		const destination = inviteFromSearch
			? `/join/${encodeURIComponent(inviteFromSearch)}`
			: safeRedirectPath(destFromSearch, "/", ["/login", "/signup"])

		// Vault not set up → redirect to setup while preserving redirect/invite.
		if (!me.vault_setup_complete) {
			const destUrl = new URL(destination, "http://zenv.local")
			const invite =
				inviteFromSearch ??
				(destUrl.searchParams.get("invite") ?? undefined)
			if (destUrl.pathname === "/vault-setup") {
				throw redirect({ href: destination })
			}
			throw redirect({
				to: "/vault-setup",
				search: {
					...(invite ? { invite } : {}),
					...(!invite && destination !== "/" ? { redirect: destination } : {}),
				},
			})
		}

		if (me.vault_unlocked) {
			throw redirect({ href: destination })
		}

		throw redirect({
			to: "/unlock",
			search: { redirect: destination },
		})
	},
	component: RouteComponent,
})

function RouteComponent() {
	return <Outlet />
}
