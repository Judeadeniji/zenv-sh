// Package dbschema applies Drizzle SQL migrations from apps/identity/drizzle.
package dbschema

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// findDrizzleDir walks up from start until apps/identity/drizzle exists (works from repo root or any api/ subdir).
func findDrizzleDir(start string) (string, error) {
	dir := start
	for {
		candidate := filepath.Join(dir, "apps", "identity", "drizzle")
		if st, err := os.Stat(candidate); err == nil && st.IsDir() {
			return candidate, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("drizzle directory not found in %s or its parents", start)
		}
		dir = parent
	}
}

// Sync applies sorted *.sql from apps/identity/drizzle. If the schema already exists (sessions table),
// only additive patches run — same rules as API integration tests on reused containers.
func Sync(ctx context.Context, db *sql.DB) error {
	if _, err := db.ExecContext(ctx, "SELECT pg_advisory_lock(1234)"); err != nil {
		return fmt.Errorf("lock for migration: %w", err)
	}
	defer db.ExecContext(ctx, "SELECT pg_advisory_unlock(1234)")

	var sessionsExists bool
	err := db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM information_schema.tables WHERE table_schema='public' AND table_name='sessions')`,
	).Scan(&sessionsExists)
	if err != nil {
		return fmt.Errorf("check schema existence: %w", err)
	}

	if sessionsExists {
		return ensureAdditiveMigrations(ctx, db)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getwd: %w", err)
	}
	migrationDir, err := findDrizzleDir(cwd)
	if err != nil {
		return err
	}

	entries, err := os.ReadDir(migrationDir)
	if err != nil {
		return fmt.Errorf("read drizzle migrations at %s: %w", migrationDir, err)
	}

	var sqlFiles []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			sqlFiles = append(sqlFiles, e.Name())
		}
	}
	sort.Strings(sqlFiles)

	for _, file := range sqlFiles {
		content, err := os.ReadFile(filepath.Join(migrationDir, file))
		if err != nil {
			return fmt.Errorf("read migration %s: %w", file, err)
		}
		if _, err := db.ExecContext(ctx, string(content)); err != nil {
			return fmt.Errorf("apply migration %s: %w", file, err)
		}
	}

	return nil
}

func ensureAdditiveMigrations(ctx context.Context, db *sql.DB) error {
	var hasMetadata bool
	err := db.QueryRowContext(ctx,
		`SELECT EXISTS(
			SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = 'vault_items' AND column_name = 'metadata'
		)`,
	).Scan(&hasMetadata)
	if err != nil {
		return fmt.Errorf("check vault_items.metadata: %w", err)
	}
	if !hasMetadata {
		var hasVaultItems bool
		if err = db.QueryRowContext(ctx,
			`SELECT EXISTS(
				SELECT 1 FROM information_schema.tables
				WHERE table_schema = 'public' AND table_name = 'vault_items'
			)`,
		).Scan(&hasVaultItems); err != nil {
			return fmt.Errorf("check vault_items table: %w", err)
		}
		if hasVaultItems {
			if _, err := db.ExecContext(ctx,
				`ALTER TABLE "vault_items" ADD COLUMN IF NOT EXISTS "metadata" jsonb DEFAULT '{}'::jsonb NOT NULL`,
			); err != nil {
				return fmt.Errorf("add vault_items.metadata: %w", err)
			}
		}
	}

	if err := ensureOrgKeySchema(ctx, db); err != nil {
		return err
	}
	if err := ensureOnboardingSchema(ctx, db); err != nil {
		return err
	}
	return nil
}

// ensureOrgKeySchema brings reused test containers up to migration 0006
// without touching data that is already in the new shape. It is idempotent.
func ensureOrgKeySchema(ctx context.Context, db *sql.DB) error {
	statements := []string{
		// Legacy server-generated private keys are meaningless now: clients
		// never held them. Drop the column so the server never stores private key material.
		`ALTER TABLE org_keypairs DROP COLUMN IF EXISTS private_key`,
		`CREATE TABLE IF NOT EXISTS org_key_grants (
			id                      UUID DEFAULT gen_random_uuid() PRIMARY KEY,
			org_id                  UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
			user_id                 UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			wrapped_org_private_key BYTEA NOT NULL,
			granted_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
			UNIQUE (org_id, user_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_org_key_grants_org_id ON org_key_grants(org_id)`,
		`CREATE INDEX IF NOT EXISTS idx_org_key_grants_user_id ON org_key_grants(user_id)`,
		`ALTER TABLE project_key_grants ALTER COLUMN user_id DROP NOT NULL`,
		`UPDATE project_key_grants SET org_id = NULL WHERE org_id IS NOT NULL AND user_id IS NOT NULL`,
		`DO $$
		BEGIN
			IF NOT EXISTS (
				SELECT 1 FROM pg_constraint
				WHERE conname = 'org_keypairs_org_id_fkey'
				  AND conrelid = 'org_keypairs'::regclass
			) THEN
				ALTER TABLE org_keypairs
				ADD CONSTRAINT org_keypairs_org_id_fkey
				FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE;
			END IF;
			IF NOT EXISTS (
				SELECT 1 FROM pg_constraint
				WHERE conname = 'project_key_grants_scope_check'
				  AND conrelid = 'project_key_grants'::regclass
			) THEN
				ALTER TABLE project_key_grants
				ADD CONSTRAINT project_key_grants_scope_check
				CHECK ((org_id IS NOT NULL AND user_id IS NULL)
					OR (org_id IS NULL AND user_id IS NOT NULL));
			END IF;
			IF NOT EXISTS (
				SELECT 1 FROM pg_constraint
				WHERE conname = 'project_key_grants_org_id_fkey'
				  AND conrelid = 'project_key_grants'::regclass
			) THEN
				ALTER TABLE project_key_grants
				ADD CONSTRAINT project_key_grants_org_id_fkey
				FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE;
			END IF;
		END $$`,
	}
	for i, stmt := range statements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("ensure org key schema step %d: %w", i, err)
		}
	}
	return nil
}

// ensureOnboardingSchema brings reused test containers up to migration 0007.
func ensureOnboardingSchema(ctx context.Context, db *sql.DB) error {
	statements := []string{
		`CREATE TABLE IF NOT EXISTS onboarding_states (
			id                  UUID DEFAULT gen_random_uuid() PRIMARY KEY,
			user_id             UUID NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
			run_id              UUID NOT NULL DEFAULT gen_random_uuid(),
			invitation_id       TEXT,
			org_id              UUID REFERENCES organizations(id) ON DELETE SET NULL,
			pending_project_id  UUID,
			project_id          UUID REFERENCES projects(id) ON DELETE SET NULL,
			project_skipped     BOOLEAN NOT NULL DEFAULT false,
			import_skipped      BOOLEAN NOT NULL DEFAULT false,
			import_completed_at TIMESTAMPTZ,
			completed_at        TIMESTAMPTZ,
			created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX IF NOT EXISTS idx_onboarding_states_user_id ON onboarding_states(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_onboarding_states_org_id ON onboarding_states(org_id)`,
		`CREATE INDEX IF NOT EXISTS idx_onboarding_states_project_id ON onboarding_states(project_id)`,
	}
	for i, stmt := range statements {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("ensure onboarding schema step %d: %w", i, err)
		}
	}
	return nil
}
