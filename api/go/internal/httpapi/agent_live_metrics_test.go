package httpapi

import (
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestLiveMetricsSample(t *testing.T) {
	now := time.Date(2026, time.November, 25, 1, 0, 0, 0, time.UTC)
	got := liveMetricsSample(map[string]any{
		"cpu_percent": float32(12.5), "memory_total_bytes": uint64(1024),
		"memory_available_bytes": uint64(0), "hostname": "not in public metrics",
	}, now)
	want := fiber.Map{
		"cpu_percent": 12.5, "memory_available_bytes": int64(0),
		"memory_total_bytes": int64(1024), "sampled_at": "2026-11-25T01:00:00Z",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("sample = %#v, want %#v", got, want)
	}
	for _, cpu := range []any{math.NaN(), math.Inf(1), -1.0, 101.0, "12.5"} {
		got := liveMetricsSample(map[string]any{"cpu_percent": cpu, "memory_total_bytes": uint64(1024), "memory_available_bytes": uint64(2048)}, now)
		if len(got) != 0 {
			t.Fatalf("invalid metrics accepted: %#v", got)
		}
	}
}
