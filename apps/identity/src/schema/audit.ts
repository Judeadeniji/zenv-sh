import { sql } from "drizzle-orm";
import {
	check,
	index,
	inet,
	jsonb,
	pgTable,
	primaryKey,
	text,
	timestamp,
	uuid,
} from "drizzle-orm/pg-core";
import { bytea } from "../pg-custom-types.js";

/**
 * Audit log (migration 0003). The table is RANGE-partitioned by created_at
 * in SQL; partitions are created by the API retention worker at runtime.
 * This model represents the logical table so future column diffs work;
 * the partition clause itself lives only in the custom migration.
 */
export const auditLogs = pgTable(
	"audit_logs",
	{
		id: uuid().defaultRandom().notNull(),
		projectId: uuid("project_id"),
		userId: uuid("user_id"),
		tokenId: uuid("token_id"),
		action: text("action").notNull(),
		secretHash: bytea("secret_hash"),
		ip: inet("ip"),
		userAgent: text("user_agent"),
		result: text("result").default("success").notNull(),
		metadata: jsonb("metadata"),
		createdAt: timestamp("created_at", { withTimezone: true, mode: "string" })
			.defaultNow()
			.notNull(),
	},
	(table) => [
		// Name matches the constraint migration 0003 installed
		// (Postgres default for an unnamed PRIMARY KEY), so future
		// generated migrations target the constraint that exists.
		primaryKey({ name: "audit_logs_pkey", columns: [table.id, table.createdAt] }),
		check(
			"audit_logs_result_check",
			sql`result IN ('success', 'denied', 'error')`,
		),
		index("idx_audit_logs_project_time").on(table.projectId, table.createdAt),
		index("idx_audit_logs_user_time").on(table.userId, table.createdAt),
	],
);
