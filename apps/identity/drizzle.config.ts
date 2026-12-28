import { defineConfig } from "drizzle-kit";

// Dev-time tool only (generate/check). Production migrations run via
// src/migrate.ts as a deploy step; drizzle-kit is not in the runtime image.
// Reads DATABASE_URL directly so generate/check do not require the full
// auth environment.
export default defineConfig({
  schema: "./src/schema",
  out: "./drizzle",
  dialect: "postgresql",
  dbCredentials: {
    url: process.env.DATABASE_URL ?? "",
  },
});
