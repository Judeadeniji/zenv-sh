package audit

import (
	"context"
	"fmt"
	"log/slog"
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
	for _, name := range expiredPartitions(existing, now, policy.RetainMonths) {
		if err := w.dropPartition(ctx, name); err != nil {
			slog.Error("audit: drop partition", "name", name, "error", err)
		}
	}
}

// existingPartitions returns the names of audit_logs child partitions.
func (w *Writer) existingPartitions(ctx context.Context) ([]string, error) {
	rows, err := w.db.QueryContext(ctx, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class c ON c.oid = i.inhrelid
		WHERE i.inhparent = 'public.audit_logs'::regclass`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// expiredPartitions selects, from existing partition names, those whose
// month is at or before the retention cutoff month (now minus
// retainMonths). Names that do not parse as audit_logs_YYYY_MM are never
// selected, so a manually created partition is left alone.
func expiredPartitions(names []string, now time.Time, retainMonths int) []string {
	cutoff := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).
		AddDate(0, -retainMonths, 0)

	var expired []string
	for _, name := range names {
		month, ok := parsePartitionMonth(name)
		if !ok {
			continue
		}
		if !month.After(cutoff) {
			expired = append(expired, name)
		}
	}
	return expired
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
	_, err := w.db.ExecContext(ctx, query)
	if err != nil {
		slog.Error("audit: create partition failed", "query", query, "error", err)
		return err
	}
	slog.Debug("audit: partition ensured", "name", name)
	return err
}

func (w *Writer) dropPartition(ctx context.Context, name string) error {
	// Same as createPartition: DDL identifiers cannot be parameterized.
	// name comes from expiredPartitions, which only selects names that
	// parse as audit_logs_YYYY_MM, so the value is always safe.
	query := fmt.Sprintf(`DROP TABLE IF EXISTS public.%s`, name)
	_, err := w.db.ExecContext(ctx, query)
	if err == nil {
		slog.Info("audit: partition dropped", "name", name)
	}
	return err
}
func partitionName(t time.Time) string {
	return fmt.Sprintf("audit_logs_%04d_%02d", t.Year(), t.Month())
}
