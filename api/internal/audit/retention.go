package audit

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
)

// RetentionPolicy configures audit log partition lifecycle.
type RetentionPolicy struct {
	RetainMonths int // Drop partitions older than this (default: 12)
	CreateAhead  int // Create partitions this many months ahead (default: 3)
}

// StartRetention runs a daily background goroutine that creates future
// partitions and drops expired ones. Cancel the context to stop.
func (w *Writer) StartRetention(ctx context.Context, policy RetentionPolicy) {
	if policy.RetainMonths <= 0 {
		policy.RetainMonths = 12
	}
	if policy.CreateAhead <= 0 {
		policy.CreateAhead = 3
	}

	// Run immediately on startup, then daily.
	go func() {
		w.runRetention(ctx, policy)

		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				w.runRetention(ctx, policy)
			}
		}
	}()

	slog.Debug("audit: retention worker started", "retain_months", policy.RetainMonths, "create_ahead", policy.CreateAhead)
}

func (w *Writer) runRetention(ctx context.Context, policy RetentionPolicy) {
	// Bound the whole run so DDL waiting on a lock cannot pile up
	// goroutines across daily ticks. This runs in the background and
	// never blocks HTTP startup or health checks.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	now := time.Now().UTC()

	// Create future partitions.
	for i := 0; i <= policy.CreateAhead; i++ {
		t := now.AddDate(0, i, 0)
		if err := w.createPartition(ctx, t); err != nil {
			slog.Error("audit: create partition", "month", t.Format("2006_01"), "error", err)
		}
	}

	// Drop expired partitions. Only partitions that actually exist are
	// dropped: on a fresh database this is zero DDL statements, and the
	// "partition dropped" log line always means a real drop.
	existing, err := w.existingPartitions(ctx)
	if err != nil {
		slog.Error("audit: list partitions", "error", err)
		return
	}
	for _, part := range expiredPartitions(existing, now, policy.RetainMonths) {
		if err := w.dropPartition(ctx, part); err != nil {
			slog.Error("audit: drop partition", "schema", part.schema, "name", part.name, "error", err)
		}
	}
}

// partitionRef is the discovered identity of one audit_logs child
// partition. Schema and OID are carried through to deletion so the
// worker drops the table it discovered, not a same-named table in
// public: a partition attached to public.audit_logs can live in
// another schema, and public may hold an unrelated table with the
// same name.
type partitionRef struct {
	schema string
	name   string
	oid    uint32
	bound  string
}

// existingPartitions returns the child partitions of public.audit_logs
// with their schema, OID, and partition bound expression.
func (w *Writer) existingPartitions(ctx context.Context) ([]partitionRef, error) {
	rows, err := w.db.QueryContext(ctx, `
		SELECT n.nspname, c.relname, c.oid, pg_get_expr(c.relpartbound, c.oid)
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE i.inhparent = 'public.audit_logs'::regclass`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var parts []partitionRef
	for rows.Next() {
		var part partitionRef
		var bound sql.NullString
		if err := rows.Scan(&part.schema, &part.name, &part.oid, &bound); err != nil {
			return nil, err
		}
		part.bound = bound.String
		parts = append(parts, part)
	}
	return parts, rows.Err()
}

// expiredPartitions selects, from existing partitions, those whose
// whole month is older than the retention period. The cutoff month
// itself is kept: on 2026-12-28 with 12-month retention, the
// 2025-12 partition still holds records younger than 12 months, so
// only months strictly before 2025-12 expire. A partition is only
// selected when its name parses as audit_logs_YYYY_MM and its actual
// partition bound is exactly that month, so a mislabeled or manually
// created partition is left alone.
func expiredPartitions(parts []partitionRef, now time.Time, retainMonths int) []partitionRef {
	cutoff := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).
		AddDate(0, -retainMonths, 0)

	var expired []partitionRef
	for _, part := range parts {
		month, ok := parsePartitionMonth(part.name)
		if !ok || !month.Before(cutoff) {
			continue
		}
		if !boundMatchesMonth(part.bound, month) {
			continue
		}
		expired = append(expired, part)
	}
	return expired
}

var boundDateRe = regexp.MustCompile(`'(\d{4}-\d{2}-\d{2})`)

// boundMatchesMonth reports whether a pg_get_expr partition bound is
// exactly [month start, next month start).
func boundMatchesMonth(bound string, month time.Time) bool {
	dates := boundDateRe.FindAllStringSubmatch(bound, -1)
	if len(dates) != 2 {
		return false
	}
	start := month.Format("2006-01-02")
	end := month.AddDate(0, 1, 0).Format("2006-01-02")
	return dates[0][1] == start && dates[1][1] == end
}

func quoteIdent(ident string) string {
	return `"` + strings.ReplaceAll(ident, `"`, `""`) + `"`
}

func parsePartitionMonth(name string) (time.Time, bool) {
	const prefix = "audit_logs_"
	if len(name) != len(prefix)+7 || name[:len(prefix)] != prefix {
		return time.Time{}, false
	}
	t, err := time.Parse("2006_01", name[len(prefix):])
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func (w *Writer) createPartition(ctx context.Context, t time.Time) error {
	name := partitionName(t)
	start := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)

	// Table name is interpolated directly because Postgres does not accept
	// parameterized identifiers in DDL. partitionName() only produces
	// "audit_logs_YYYY_MM" from a time.Time, so there is no injection surface.
	query := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS public.%s PARTITION OF public.audit_logs FOR VALUES FROM ('%s') TO ('%s')`,
		name,
		start.Format("2006-01-02"),
		end.Format("2006-01-02"),
	)
	if _, err := w.db.ExecContext(ctx, query); err != nil {
		slog.Error("audit: create partition failed", "query", query, "error", err)
		return err
	}
	// CREATE TABLE IF NOT EXISTS silently succeeds when an unrelated
	// table already owns the name, leaving inserts for this month
	// with nowhere to go. Verify the name is really this month's
	// partition of public.audit_logs.
	var bound sql.NullString
	err := w.db.QueryRowContext(ctx, `
		SELECT pg_get_expr(c.relpartbound, c.oid)
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE i.inhparent = 'public.audit_logs'::regclass
		  AND n.nspname = 'public' AND c.relname = $1`, name).Scan(&bound)
	if err != nil {
		return fmt.Errorf("partition %s is not attached to public.audit_logs: %w", name, err)
	}
	if !boundMatchesMonth(bound.String, start) {
		return fmt.Errorf("partition %s has unexpected bound %q", name, bound.String)
	}
	slog.Debug("audit: partition ensured", "name", name)
	return nil
}

func (w *Writer) dropPartition(ctx context.Context, part partitionRef) error {
	// DDL identifiers cannot be parameterized; schema and name come
	// from the catalog and are quoted. The drop runs in a transaction
	// that locks the discovered table and re-verifies its identity
	// (OID, schema, name, parent membership, bound) under that lock,
	// so a table swapped in after discovery is never dropped.
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	qualified := quoteIdent(part.schema) + "." + quoteIdent(part.name)
	if _, err := tx.ExecContext(ctx, "LOCK TABLE "+qualified+" IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}

	var bound sql.NullString
	err = tx.QueryRowContext(ctx, `
		SELECT pg_get_expr(c.relpartbound, c.oid)
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE i.inhparent = 'public.audit_logs'::regclass
		  AND c.oid = $1 AND n.nspname = $2 AND c.relname = $3`,
		part.oid, part.schema, part.name).Scan(&bound)
	if err != nil {
		return fmt.Errorf("partition %s.%s identity changed since discovery, not dropping: %w", part.schema, part.name, err)
	}
	month, ok := parsePartitionMonth(part.name)
	if !ok || !boundMatchesMonth(bound.String, month) {
		return fmt.Errorf("partition %s.%s bound %q no longer matches its month, not dropping", part.schema, part.name, bound.String)
	}

	if _, err := tx.ExecContext(ctx, "DROP TABLE "+qualified); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	slog.Info("audit: partition dropped", "schema", part.schema, "name", part.name)
	return nil
}

func partitionName(t time.Time) string {
	return fmt.Sprintf("audit_logs_%04d_%02d", t.Year(), t.Month())
}
