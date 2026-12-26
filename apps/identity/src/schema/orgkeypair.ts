import { pgTable, uuid, timestamp, index } from "drizzle-orm/pg-core";
import { bytea } from "../pg-custom-types";

export const orgKeypairs = pgTable(
    "org_keypairs",
    {
        id: uuid().defaultRandom().primaryKey().notNull(),
        org_id: uuid("org_id").notNull().unique(),
        public_key: bytea("public_key").notNull(),
        private_key: bytea("private_key").notNull(),
        created_at: timestamp("created_at", { withTimezone: true, mode: "string" })
            .defaultNow()
            .notNull(),
        updated_at: timestamp("updated_at", { withTimezone: true, mode: "string" })
            .defaultNow()
            .notNull(),
    },
    (table) => [
        index("idx_org_keypairs_org_id").on(table.org_id),
    ],
);
