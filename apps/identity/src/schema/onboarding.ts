import {
	boolean,
	index,
	pgTable,
	text,
	timestamp,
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
		userId: uuid("user_id")
			.notNull()
			.unique()
			.references(() => users.id, { onDelete: "cascade" }),
		runId: uuid("run_id").defaultRandom().notNull(),
		invitationId: text("invitation_id"),
		orgId: uuid("org_id").references(() => organizations.id, {
			onDelete: "set null",
		}),
		pendingProjectId: uuid("pending_project_id"),
		projectId: uuid("project_id").references(() => projects.id, {
			onDelete: "set null",
		}),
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
		index("idx_onboarding_states_user_id").on(table.userId),
		index("idx_onboarding_states_org_id").on(table.orgId),
		index("idx_onboarding_states_project_id").on(table.projectId),
	],
);
