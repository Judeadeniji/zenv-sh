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

var boundLiteralRe = regexp.MustCompile(`'([^']+)'`)

// boundLayouts are the shapes PostgreSQL renders TIMESTAMPTZ bounds
// in: a full timestamp with a numeric offset (hour, hour:minute, or
// hour:minute:second for historical zones), optionally fractional.
var boundLayouts = []string{
	"2006-01-02 15:04:05.999999999-07",
	"2006-01-02 15:04:05.999999999-07:00",
	"2006-01-02 15:04:05.999999999-07:00:00",
}

// parseBoundInstant parses one complete partition-bound timestamp,
// including its offset, into the instant it denotes. A literal
// without an offset (a bare date, MINVALUE, infinity) is rejected:
// its instant depends on the session timezone, so it cannot be
// compared safely against a UTC month boundary.
func parseBoundInstant(literal string) (time.Time, bool) {
	for _, layout := range boundLayouts {
		if t, err := time.Parse(layout, literal); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// boundMatchesMonth reports whether a pg_get_expr partition bound is
// exactly [month start, next month start) as instants. Comparing
// complete timestamps, not displayed dates, matters because
// PostgreSQL renders TIMESTAMPTZ bounds in the session timezone: a
// UTC-midnight boundary can render on the previous date (for example
// 2025-10-31 20:00:00-04), and an upper bound extending into the
// retained month (2025-12-01 12:00:00+00) must not pass as the month
// boundary. Session-timezone rendering therefore neither skips a
// valid expired partition nor admits one holding retained records.
func boundMatchesMonth(bound string, month time.Time) bool {
	literals := boundLiteralRe.FindAllStringSubmatch(bound, -1)
	if len(literals) != 2 {
		return false
	}
	start, ok := parseBoundInstant(literals[0][1])
	if !ok {
		return false
	}
	end, ok := parseBoundInstant(literals[1][1])
	if !ok {
		return false
	}
	monthStart := time.Date(month.Year(), month.Month(), 1, 0, 0, 0, 0, time.UTC)
	return start.Equal(monthStart) && end.Equal(monthStart.AddDate(0, 1, 0))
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
	// Boundary literals carry an explicit UTC offset so the instants do
	// not depend on the session timezone of the connection creating them.
	query := fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS public.%s PARTITION OF public.audit_logs FOR VALUES FROM ('%s') TO ('%s')`,
		name,
		start.Format("2006-01-02 15:04:05+00"),
		end.Format("2006-01-02 15:04:05+00"),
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

	// Lock the parent before the child. DROP TABLE takes a lock on
	// public.audit_logs as well as the child, while a concurrent
	// audit-list COUNT locks the parent first and then the child;
	// locking child-then-parent here would deadlock against it and
	// PostgreSQL would abort one side. ONLY keeps the parent lock
	// from recursing into every partition; the child is locked
	// explicitly next, and identity is re-verified under both locks.
	if _, err := tx.ExecContext(ctx, "LOCK TABLE ONLY public.audit_logs IN ACCESS EXCLUSIVE MODE"); err != nil {
		return err
	}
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
