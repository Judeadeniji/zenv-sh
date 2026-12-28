package audit

import (
	"fmt"
	"reflect"
	"testing"
	"time"
)

// part builds a partitionRef whose bound is exactly its named month,
// as pg_get_expr would report it for a monthly partition.
func part(schema, name string) partitionRef {
	month, ok := parsePartitionMonth(name)
	bound := ""
	if ok {
		bound = fmt.Sprintf("FOR VALUES FROM ('%s 00:00:00+00') TO ('%s 00:00:00+00')",
			month.Format("2006-01-02"), month.AddDate(0, 1, 0).Format("2006-01-02"))
	}
	return partitionRef{schema: schema, name: name, bound: bound}
}

func parts(names ...string) []partitionRef {
	var out []partitionRef
	for _, name := range names {
		out = append(out, part("public", name))
	}
	return out
}

func TestExpiredPartitions(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		existing     []partitionRef
		retainMonths int
		want         []partitionRef
	}{
		{
			name:         "fresh database has nothing to drop",
			existing:     parts("audit_logs_2026_12", "audit_logs_2027_01", "audit_logs_2027_02", "audit_logs_2027_03"),
			retainMonths: 12,
			want:         nil,
		},
		{
			// The cutoff month (2025-12) still holds records younger
			// than 12 months on 2026-12-28, so it must be kept; only
			// months strictly before it expire.
			name:         "cutoff month is kept, older months expire",
			existing:     parts("audit_logs_2025_11", "audit_logs_2025_12", "audit_logs_2026_01", "audit_logs_2026_12"),
			retainMonths: 12,
			want:         parts("audit_logs_2025_11"),
		},
		{
			name:         "very old partitions are caught, not just a scan window",
			existing:     parts("audit_logs_2019_05", "audit_logs_2026_12"),
			retainMonths: 12,
			want:         parts("audit_logs_2019_05"),
		},
		{
			name:         "unparseable names are never dropped",
			existing:     parts("audit_logs_default", "audit_logs_2020_13", "audit_logs_2020_1", "other_2020_01", "audit_logs_2020_01_extra"),
			retainMonths: 12,
			want:         nil,
		},
		{
			name: "bound that does not match the named month is never dropped",
			existing: []partitionRef{
				{schema: "public", name: "audit_logs_2020_01", bound: "FOR VALUES FROM ('2020-01-01 00:00:00+00') TO ('2021-01-01 00:00:00+00')"},
				{schema: "public", name: "audit_logs_2020_02", bound: "DEFAULT"},
				{schema: "public", name: "audit_logs_2020_03", bound: ""},
			},
			retainMonths: 12,
			want:         nil,
		},
		{
			// A partition attached to public.audit_logs can live in
			// another schema; its identity, not just its name, is
			// carried to deletion.
			name:         "partition in another schema keeps its identity",
			existing:     []partitionRef{part("archive", "audit_logs_2020_01")},
			retainMonths: 12,
			want:         []partitionRef{part("archive", "audit_logs_2020_01")},
		},
		{
			name:         "no partitions",
			existing:     nil,
			retainMonths: 12,
			want:         nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := expiredPartitions(tt.existing, now, tt.retainMonths)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("expiredPartitions(%v) = %v, want %v", tt.existing, got, tt.want)
			}
		})
	}
}

func TestExpiredPartitionsBoundary(t *testing.T) {
	// At the first instant of 2027-01, every record in the 2025-12
	// partition is at least 12 months old, so it expires. One second
	// earlier it must be kept.
	existing := parts("audit_logs_2025_12")

	before := time.Date(2026, 12, 31, 23, 59, 59, 0, time.UTC)
	if got := expiredPartitions(existing, before, 12); len(got) != 0 {
		t.Errorf("before boundary: got %v, want none", got)
	}

	at := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	if got := expiredPartitions(existing, at, 12); len(got) != 1 {
		t.Errorf("at boundary: got %v, want the 2025-12 partition", got)
	}
}

func TestQuoteIdent(t *testing.T) {
	if got := quoteIdent("public"); got != `"public"` {
		t.Errorf("quoteIdent(public) = %s", got)
	}
	if got := quoteIdent(`we"ird`); got != `"we""ird"` {
		t.Errorf("quoteIdent with quote = %s", got)
	}
}

func TestBoundMatchesMonth(t *testing.T) {
	month := time.Date(2025, 11, 1, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name  string
		bound string
		want  bool
	}{
		{
			name:  "exact UTC boundaries",
			bound: "FOR VALUES FROM ('2025-11-01 00:00:00+00') TO ('2025-12-01 00:00:00+00')",
			want:  true,
		},
		{
			// PostgreSQL renders TIMESTAMPTZ bounds in the session
			// timezone: UTC midnight in a UTC-4 session displays on
			// the previous date. The instants are still the month
			// boundaries, so this must match, not be skipped.
			name:  "rendered in UTC-4 session timezone",
			bound: "FOR VALUES FROM ('2025-10-31 20:00:00-04') TO ('2025-11-30 20:00:00-04')",
			want:  true,
		},
		{
			name:  "rendered in UTC+5:30 session timezone",
			bound: "FOR VALUES FROM ('2025-11-01 05:30:00+05:30') TO ('2025-12-01 05:30:00+05:30')",
			want:  true,
		},
		{
			name:  "fractional seconds at exact boundary",
			bound: "FOR VALUES FROM ('2025-11-01 00:00:00.000000+00') TO ('2025-12-01 00:00:00.000000+00')",
			want:  true,
		},
		{
			// Date-only comparison passed this: the upper bound
			// extends twelve hours into the retained month, so
			// dropping it would delete retained records.
			name:  "upper bound extends into retained month",
			bound: "FOR VALUES FROM ('2025-11-01 00:00:00+00') TO ('2025-12-01 12:00:00+00')",
			want:  false,
		},
		{
			name:  "upper bound one second into retained month",
			bound: "FOR VALUES FROM ('2025-11-01 00:00:00+00') TO ('2025-12-01 00:00:01+00')",
			want:  false,
		},
		{
			name:  "lower bound before month start",
			bound: "FOR VALUES FROM ('2025-10-31 23:00:00+00') TO ('2025-12-01 00:00:00+00')",
			want:  false,
		},
		{
			name:  "lower bound after month start",
			bound: "FOR VALUES FROM ('2025-11-01 01:00:00+00') TO ('2025-12-01 00:00:00+00')",
			want:  false,
		},
		{
			// Displayed dates look like the month boundaries, but
			// the offsets shift both instants off them.
			name:  "boundary dates with shifting offsets",
			bound: "FOR VALUES FROM ('2025-11-01 00:00:00-04') TO ('2025-12-01 00:00:00-04')",
			want:  false,
		},
		{
			name:  "bare dates without offset are ambiguous",
			bound: "FOR VALUES FROM ('2025-11-01') TO ('2025-12-01')",
			want:  false,
		},
		{
			name:  "timestamps without offset are ambiguous",
			bound: "FOR VALUES FROM ('2025-11-01 00:00:00') TO ('2025-12-01 00:00:00')",
			want:  false,
		},
		{name: "default partition", bound: "DEFAULT", want: false},
		{name: "empty bound", bound: "", want: false},
		{
			name:  "minvalue lower bound",
			bound: "FOR VALUES FROM (MINVALUE) TO ('2025-12-01 00:00:00+00')",
			want:  false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := boundMatchesMonth(tt.bound, month); got != tt.want {
				t.Errorf("boundMatchesMonth(%q) = %v, want %v", tt.bound, got, tt.want)
			}
		})
	}
}

func TestExpiredPartitionsTimezoneRenderedBound(t *testing.T) {
	// An expired partition whose bound PostgreSQL renders in a UTC-4
	// session timezone must still be selected; the old date-only
	// comparison skipped it on every run.
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	existing := []partitionRef{
		{schema: "public", name: "audit_logs_2025_11",
			bound: "FOR VALUES FROM ('2025-10-31 20:00:00-04') TO ('2025-11-30 20:00:00-04')"},
		{schema: "public", name: "audit_logs_2025_10",
			bound: "FOR VALUES FROM ('2025-10-01 00:00:00+00') TO ('2025-11-01 12:00:00+00')"},
	}
	got := expiredPartitions(existing, now, 12)
	if len(got) != 1 || got[0].name != "audit_logs_2025_11" {
		t.Errorf("expiredPartitions = %v, want only audit_logs_2025_11", got)
	}
}
