-- Add granular permission values to the permission enum.
-- read_write remains the backward-compatible "read + all writes" value.
ALTER TYPE "public"."permission" ADD VALUE IF NOT EXISTS 'create';
--> statement-breakpoint
ALTER TYPE "public"."permission" ADD VALUE IF NOT EXISTS 'update';
--> statement-breakpoint
ALTER TYPE "public"."permission" ADD VALUE IF NOT EXISTS 'delete';
--> statement-breakpoint
ALTER TYPE "public"."permission" ADD VALUE IF NOT EXISTS 'write';
--> statement-breakpoint