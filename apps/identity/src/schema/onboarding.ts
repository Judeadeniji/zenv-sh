import {
	boolean,
	foreignKey,
	index,
	pgTable,
	text,
	timestamp,
	unique,
	uuid,
} from "drizzle-orm/pg-core";
import { organizations, users } from "./auth.js";
import { projects } from "./project.js";

/**
 * Resumable onboarding state machine (migration 0007).
 * One row per user; stores only progress facts, never secrets or keys.
 */
export const onboardingStates = pgTable(
	"onboarding_states",
	{
		id: uuid().defaultRandom().primaryKey().notNull(),
		userId: uuid("user_id").notNull(),
		runId: uuid("run_id").defaultRandom().notNull(),
		invitationId: text("invitation_id"),
		orgId: uuid("org_id"),
		pendingProjectId: uuid("pending_project_id"),
		projectId: uuid("project_id"),
		projectSkipped: boolean("project_skipped").default(false).notNull(),
		importSkipped: boolean("import_skipped").default(false).notNull(),
		importCompletedAt: timestamp("import_completed_at", {
			withTimezone: true,
			mode: "string",
		}),
		completedAt: timestamp("completed_at", {
			withTimezone: true,
			mode: "string",
		}),
		createdAt: timestamp("created_at", { withTimezone: true, mode: "string" })
			.defaultNow()
			.notNull(),
		updatedAt: timestamp("updated_at", { withTimezone: true, mode: "string" })
			.defaultNow()
			.notNull(),
	},
	(table) => [
		// Constraint names match what migration 0007 installed
		// (Postgres defaults for unnamed UNIQUE/REFERENCES), so
		// future generated migrations target constraints that exist.
		unique("onboarding_states_user_id_key").on(table.userId),
		foreignKey({
			columns: [table.userId],
			foreignColumns: [users.id],
			name: "onboarding_states_user_id_fkey",
		}).onDelete("cascade"),
		foreignKey({
			columns: [table.orgId],
			foreignColumns: [organizations.id],
			name: "onboarding_states_org_id_fkey",
		}).onDelete("set null"),
		foreignKey({
			columns: [table.projectId],
			foreignColumns: [projects.id],
			name: "onboarding_states_project_id_fkey",
		}).onDelete("set null"),
		index("idx_onboarding_states_user_id").on(table.userId),
		index("idx_onboarding_states_org_id").on(table.orgId),
		index("idx_onboarding_states_project_id").on(table.projectId),
	],
);
