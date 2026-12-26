import { pgTable, uuid, timestamp, index, foreignKey, unique } from "drizzle-orm/pg-core";
import { bytea } from "../pg-custom-types";
import { organizations, users } from "./auth";

/**
 * Organization public key (client-generated X25519 public key).
 * The matching private key is never stored here — it is wrapped per-member
 * in `org_key_grants`.
 */
export const orgKeypairs = pgTable(
    "org_keypairs",
    {
        id: uuid().defaultRandom().primaryKey().notNull(),
        orgId: uuid("org_id").notNull(),
        publicKey: bytea("public_key").notNull(),
        createdAt: timestamp("created_at", { withTimezone: true, mode: "string" })
            .defaultNow()
            .notNull(),
        updatedAt: timestamp("updated_at", { withTimezone: true, mode: "string" })
            .defaultNow()
            .notNull(),
    },
    (table) => [
        index("idx_org_keypairs_org_id").on(table.orgId),
        foreignKey({
            columns: [table.orgId],
            foreignColumns: [organizations.id],
            name: "org_keypairs_org_id_fkey",
        }).onDelete("cascade"),
        unique("org_keypairs_org_id_key").on(table.orgId),
    ],
);

/**
 * Per-member wrapped organization private key.
 * `wrapped_org_private_key` is encrypted with the member's personal public key,
 * so the server can store it but never decrypt it.
 */
export const orgKeyGrants = pgTable(
    "org_key_grants",
    {
        id: uuid().defaultRandom().primaryKey().notNull(),
        orgId: uuid("org_id").notNull(),
        userId: uuid("user_id").notNull(),
        wrappedOrgPrivateKey: bytea("wrapped_org_private_key").notNull(),
        grantedAt: timestamp("granted_at", { withTimezone: true, mode: "string" })
            .defaultNow()
            .notNull(),
    },
    (table) => [
        index("idx_org_key_grants_org_id").on(table.orgId),
        index("idx_org_key_grants_user_id").on(table.userId),
        foreignKey({
            columns: [table.orgId],
            foreignColumns: [organizations.id],
            name: "org_key_grants_org_id_fkey",
        }).onDelete("cascade"),
        foreignKey({
            columns: [table.userId],
            foreignColumns: [users.id],
            name: "org_key_grants_user_id_fkey",
        }).onDelete("cascade"),
        unique("org_key_grants_org_id_user_id_key").on(table.orgId, table.userId),
    ],
);
