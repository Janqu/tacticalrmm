package httpapi

import (
	"testing"
	"time"
)

func TestBackupRetentionCutoff(t *testing.T) {
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	cutoff, err := backupRetentionCutoff(now, 30)
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 8, 29, 12, 0, 0, 0, time.UTC); !cutoff.Equal(want) {
		t.Fatalf("got %s want %s", cutoff, want)
	}
	for _, days := range []int{0, 3651} {
		if _, err := backupRetentionCutoff(now, days); err == nil {
			t.Fatalf("invalid retention accepted: %d", days)
		}
	}
}
