import { redisStorage } from "@better-auth/redis-storage"
import { betterAuth } from "better-auth"
import { drizzleAdapter } from "better-auth/adapters/drizzle"
import { admin, openAPI, organization, twoFactor } from "better-auth/plugins"
import { sql } from "drizzle-orm"
import { db } from "./db.js"
import * as schema from "./schema/index.js"
import { env } from "./env.js"
import { redis } from "./redis.js"

const trustedOrigins = env.TRUSTED_ORIGINS
	? env.TRUSTED_ORIGINS.split(",").map((s) => s.trim())
	: []

export const auth = betterAuth({
	appName: "zEnv",
	database: drizzleAdapter(db, {
		provider: "pg",
		schema: schema,
		usePlural: true,
		transaction: true,
	}),
	secondaryStorage: redisStorage({
		client: redis,
		keyPrefix: "better-auth:",
	}),
	emailAndPassword: {
		enabled: true,
	},
	socialProviders: {
		...(env.GITHUB_CLIENT_ID && env.GITHUB_CLIENT_SECRET
			? {
					github: {
						clientId: env.GITHUB_CLIENT_ID,
						clientSecret: env.GITHUB_CLIENT_SECRET,
					},
				}
			: {}),
		...(env.GOOGLE_CLIENT_ID && env.GOOGLE_CLIENT_SECRET
			? {
					google: {
						clientId: env.GOOGLE_CLIENT_ID,
						clientSecret: env.GOOGLE_CLIENT_SECRET,
					},
				}
			: {}),
	},
	trustedOrigins,
	session: {
		// Persist sessions in Postgres as well as Redis. With secondary
		// storage alone, Better Auth never writes the session row, so
		// no session id is generated and get-session returns a session
		// object with no `id` field. Storing in the database also makes
		// sessions survive Redis loss and lets the user-delete cascade
		// revoke them; Redis remains the read cache.
		storeSessionInDatabase: true,
		expiresIn: 60 * 60 * 24, // 24 hours (seconds)
		updateAge: 60 * 60, // refresh every hour
		cookieCache: {
			enabled: true,
			maxAge: 60 * 5, // 5 min cookie cache
		},
	},
	plugins: [
		openAPI(),
		admin({
			defaultRole: "user",
			adminRole: "admin",
			enableRoles: true,
		}),
		organization(),
		twoFactor(),
	],
	advanced: {
		crossSubDomainCookies: {
			enabled: !!env.COOKIE_DOMAIN,
			domain: env.COOKIE_DOMAIN,
		},
		// Explicitly set SameSite=Lax on session cookies. This is the primary
		// CSRF mitigation: browsers do not send SameSite=Lax cookies on
		// cross-site POST/PUT/PATCH/DELETE requests. Upgrading to "strict"
		// would also block top-level cross-site navigations.
		// NOTE: the option is `defaultCookieAttributes`; a
		// `cookieAttributes` key here is silently ignored.
		defaultCookieAttributes: {
			sameSite: "lax",
			httpOnly: true,
		},
		database: {
			generateId: "uuid",
		},
	},
})