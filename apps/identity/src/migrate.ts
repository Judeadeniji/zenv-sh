import { drizzle } from "drizzle-orm/postgres-js";
import { migrate } from "drizzle-orm/postgres-js/migrator";
import postgres from "postgres";

/**
 * One-shot migration runner, executed as a deploy step (the compose
 * `migrate` service) before the API and auth server start. Never run
 * migrations from the auth server process itself.
 *
 * Reads only DATABASE_URL so it can run without the full auth
 * environment (no Redis, no Better Auth secret). Takes a Postgres
 * advisory lock on a single dedicated connection so concurrent
 * replicas cannot race, and retries the initial connection so the
 * job can start alongside a still-booting database (bundled or
 * external).
 */

// Arbitrary fixed key; must match any other runner of these migrations.
const MIGRATION_LOCK_KEY = 727272;
const CONNECT_ATTEMPTS = 30;
const CONNECT_DELAY_MS = 2000;

async function connect(url: string) {
	for (let attempt = 1; ; attempt++) {
		const sql = postgres(url, {
			max: 1,
			// The advisory lock is session-scoped. max: 1 alone does
			// not preserve the session: postgres.js recycles
			// connections after a 30-60 minute lifetime by default,
			// which could close the connection (releasing the lock)
			// while pg_advisory_lock waits or migrations run.
			max_lifetime: 0,
			idle_timeout: 0,
		});
		try {
			await sql`select 1`;
			return sql;
		} catch (err) {
			await sql.end({ timeout: 1 }).catch(() => {});
			if (attempt >= CONNECT_ATTEMPTS) throw err;
			console.log(
				`migrate: database not ready (attempt ${attempt}/${CONNECT_ATTEMPTS}), retrying...`,
			);
			await new Promise((r) => setTimeout(r, CONNECT_DELAY_MS));
		}
	}
}

async function main() {
	const url = process.env.DATABASE_URL;
	if (!url) {
		console.error("migrate: DATABASE_URL is required");
		process.exit(1);
	}

	const sql = await connect(url);
	try {
		await sql`select pg_advisory_lock(${MIGRATION_LOCK_KEY})`;
		try {
			const db = drizzle(sql);
			await migrate(db, { migrationsFolder: "./drizzle" });
			console.log("migrate: migrations up to date");
		} finally {
			await sql`select pg_advisory_unlock(${MIGRATION_LOCK_KEY})`;
		}
	} finally {
		await sql.end();
	}
}

main().catch((err) => {
	console.error("migrate: failed:", err);
	process.exit(1);
});
