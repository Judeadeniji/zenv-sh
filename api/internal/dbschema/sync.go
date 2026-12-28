// Package dbschema applies the production Drizzle migrations for tests.
//
// It deliberately mirrors the production migration runner
// (apps/identity/src/migrate.ts): migrations listed in
// apps/identity/drizzle/meta/_journal.json are applied in journal order
// and recorded in drizzle.__drizzle_migrations with the same hash and
// created_at the Drizzle migrator writes. Test schema therefore matches
// production schema by construction. Do not add hand-rolled schema
// patches here; add a real migration instead.
package dbschema

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// migrationLockKey must match MIGRATION_LOCK_KEY in
// apps/identity/src/migrate.ts.
const migrationLockKey = 727272

type journalEntry struct {
	Idx  int    `json:"idx"`
	When int64  `json:"when"`
	Tag  string `json:"tag"`
}

type journal struct {
	Entries []journalEntry `json:"entries"`
}

// findDrizzleDir walks up from start until apps/identity/drizzle exists
// (works from repo root or any api/ subdir).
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

func loadJournal(migrationDir string) ([]journalEntry, error) {
	raw, err := os.ReadFile(filepath.Join(migrationDir, "meta", "_journal.json"))
	if err != nil {
		return nil, fmt.Errorf("read migration journal: %w", err)
	}
	var j journal
	if err := json.Unmarshal(raw, &j); err != nil {
		return nil, fmt.Errorf("parse migration journal: %w", err)
	}
	entries := j.Entries
	sort.Slice(entries, func(a, b int) bool { return entries[a].Idx < entries[b].Idx })
	return entries, nil
}

// Sync applies any journal migrations not yet recorded in
// drizzle.__drizzle_migrations, under an advisory lock held on a single
// dedicated connection. Running it again is a no-op.
func Sync(ctx context.Context, db *sql.DB) error {
	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("getwd: %w", err)
	}
	migrationDir, err := findDrizzleDir(cwd)
	if err != nil {
		return err
	}
	entries, err := loadJournal(migrationDir)
	if err != nil {
		return err
	}

	// Advisory locks are session-scoped, so everything must run on one
	// dedicated connection, not the pool.
	conn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("migration connection: %w", err)
	}
	defer conn.Close()

	if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrationLockKey); err != nil {
		return fmt.Errorf("lock for migration: %w", err)
	}
	defer conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, migrationLockKey)

	// Same tracking table the Drizzle migrator maintains.
	if _, err := conn.ExecContext(ctx, `CREATE SCHEMA IF NOT EXISTS drizzle`); err != nil {
		return fmt.Errorf("create drizzle schema: %w", err)
	}
	if _, err := conn.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS drizzle.__drizzle_migrations (
		id SERIAL PRIMARY KEY,
		hash text NOT NULL,
		created_at bigint
	)`); err != nil {
		return fmt.Errorf("create migrations table: %w", err)
	}

	var lastApplied sql.NullInt64
	if err := conn.QueryRowContext(ctx,
		`SELECT max(created_at) FROM drizzle.__drizzle_migrations`,
	).Scan(&lastApplied); err != nil {
		return fmt.Errorf("read applied migrations: %w", err)
	}

	for _, entry := range entries {
		if lastApplied.Valid && entry.When <= lastApplied.Int64 {
			continue
		}
		file := entry.Tag + ".sql"
		content, err := os.ReadFile(filepath.Join(migrationDir, file))
		if err != nil {
			return fmt.Errorf("read migration %s: %w", file, err)
		}
		// Drizzle statement breakpoints are comments to Postgres; the
		// whole file can execute as one multi-statement string.
		sqlText := strings.ReplaceAll(string(content), "--> statement-breakpoint", "")
		sum := sha256.Sum256(content)
		hash := hex.EncodeToString(sum[:])

		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", file, err)
		}
		if _, err := tx.ExecContext(ctx, sqlText); err != nil {
			tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", file, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO drizzle.__drizzle_migrations (hash, created_at) VALUES ($1, $2)`,
			hash, entry.When,
		); err != nil {
			tx.Rollback()
			return fmt.Errorf("record migration %s: %w", file, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", file, err)
		}
	}
	return nil
}
