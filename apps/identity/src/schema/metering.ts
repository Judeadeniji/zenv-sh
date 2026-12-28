import { pgTable, uuid, text, integer, timestamp, date, index, unique } from "drizzle-orm/pg-core";

export const usageDaily = pgTable(
    "usage_daily",
    {
        id: uuid().defaultRandom().primaryKey().notNull(),
        projectId: uuid("project_id").notNull(),
        env: text("env").notNull().default("development"),
        date: date("date").notNull(),
        requests: integer("requests").notNull().default(0),
        encryptedOps: integer("encrypted_ops").notNull().default(0),
        createdAt: timestamp("created_at", { withTimezone: true, mode: "string" })
            .defaultNow()
            .notNull(),
        updatedAt: timestamp("updated_at", { withTimezone: true, mode: "string" })
            .defaultNow()
            .notNull(),
    },
    (table) => [
        index("idx_usage_daily_project_date").on(table.projectId, table.date),
        index("idx_usage_daily_env_date").on(table.env, table.date),
        unique("usage_daily_project_id_env_date_key").on(table.projectId, table.env, table.date),
    ],
);
