package audit

import (
	"reflect"
	"testing"
	"time"
)

func TestExpiredPartitions(t *testing.T) {
	now := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		existing     []string
		retainMonths int
		want         []string
	}{
		{
			name:         "fresh database has nothing to drop",
			existing:     []string{"audit_logs_2026_12", "audit_logs_2027_01", "audit_logs_2027_02", "audit_logs_2027_03"},
			retainMonths: 12,
			want:         nil,
		},
		{
			name:         "months at and before cutoff expire, newer are kept",
			existing:     []string{"audit_logs_2025_11", "audit_logs_2025_12", "audit_logs_2026_01", "audit_logs_2026_12"},
			retainMonths: 12,
			want:         []string{"audit_logs_2025_11", "audit_logs_2025_12"},
		},
		{
			name:         "very old partitions are caught, not just a scan window",
			existing:     []string{"audit_logs_2019_05", "audit_logs_2026_12"},
			retainMonths: 12,
			want:         []string{"audit_logs_2019_05"},
		},
		{
			name:         "unparseable names are never dropped",
			existing:     []string{"audit_logs_default", "audit_logs_2020_13", "audit_logs_2020_1", "other_2020_01", "audit_logs_2020_01_extra"},
			retainMonths: 12,
			want:         nil,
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
