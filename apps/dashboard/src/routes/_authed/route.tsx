import { createFileRoute, Outlet, redirect } from "@tanstack/react-router"
import { meQueryOptions } from "#/lib/queries/auth"
import { safeRedirectPath } from "#/lib/redirect"

export const Route = createFileRoute("/_authed")({
	beforeLoad: async ({ context, location }) => {
		// Session + vault state check — works on both server and client
		// because meQueryOptions uses the isomorphic API client
		let me
		try {
			me = await context.queryClient.fetchQuery(meQueryOptions)
		} catch {
			throw redirect({
				to: "/login",
				search: { redirect: safeRedirectPath(location.href, "/", ["/login", "/signup"]) },
			})
		}

		// Vault not set up → redirect to setup, preserving where the user was
		// headed so setup can return them there.
		if (!me.vault_setup_complete && location.pathname !== "/vault-setup") {
			throw redirect({
				to: "/vault-setup",
				search: { redirect: safeRedirectPath(location.href) },
			})
		}

		// Pass me data to child routes via context
		return { me }
	},
	component: () => <Outlet />,
})
