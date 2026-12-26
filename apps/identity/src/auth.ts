import { redisStorage } from "@better-auth/redis-storage"
import { betterAuth } from "better-auth"
import { drizzleAdapter } from "better-auth/adapters/drizzle"
import { admin, openAPI, organization, twoFactor } from "better-auth/plugins"
import { sql } from "drizzle-orm"
import { generateKeyPairSync } from "node:crypto"
import { db } from "./db.js"
import * as schema from "./schema/index.js"
import { env } from "./env.js"
import { redis } from "./redis.js"
import { syncMemberToZenv } from "./hooks.js"

const trustedOrigins = env.TRUSTED_ORIGINS
	? env.TRUSTED_ORIGINS.split(",").map((s) => s.trim())
	: []

/**
 * Generate an X25519 keypair for an organization.
 * Returns raw 32-byte X25519 public and private keys as Buffers.
 */
function generateOrgKeypair(orgId: string): {
	public_key: Buffer
	private_key: Buffer
} {
	const { publicKey, privateKey } = generateKeyPairSync("x25519", {
		publicKeyEncoding: { type: "spki", format: "der" },
		privateKeyEncoding: { type: "pkcs8", format: "der" },
	})
	const publicKeyRaw = Buffer.from(publicKey).subarray(12) // strip 12-byte SPKI header
	const privateKeyRaw = Buffer.from(privateKey).subarray(14) // strip 14-byte PKCS8 header
	return {
		public_key: publicKeyRaw,
		private_key: privateKeyRaw,
	}
}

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
		organization({
			organizationHooks: {
				// Organization creation hooks
				beforeCreateOrganization: async ({ organization, user }) => {
					// Run custom logic before organization is created
					// Optionally modify the organization data
					return {
						data: {
							...organization,
							metadata: {
								customField: "value",
							},
						},
					}
				},

				afterCreateOrganization: async ({ organization, member, user }) => {
					// Run custom logic after organization is created
					// e.g., create default resources, send notifications, generate keypair
					if (organization.name) {
						// Generate org keypair for this organization
						// organization.id is set by Better Auth at hook time
						const { public_key, private_key } = generateOrgKeypair(organization.id)

						// Store keypair in org_keypairs table
						await db.execute(
							sql`INSERT INTO org_keypairs (org_id, public_key, private_key)
							 VALUES (${organization.id}::uuid, ${public_key}::bytea, ${private_key}::bytea)
							 ON CONFLICT (org_id) DO NOTHING`,
						)

						// Log creation
						console.log(`Created org keypair for org ${organization.id}`)
					}
				},

				// Member join flow hook: sync new members to zEnv organization_members
				afterAddMember: async ({ member, user, organization }) => {
					await syncMemberToZenv(member, organization)
				},
			},
		}),
		twoFactor(),
	],
	advanced: {
		crossSubDomainCookies: {
			enabled: !!env.COOKIE_DOMAIN,
			domain: env.COOKIE_DOMAIN,
		},
		database: {
			generateId: "uuid",
		},
	},
})