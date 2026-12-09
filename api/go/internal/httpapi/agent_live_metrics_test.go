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

func TestProcMetrics(t *testing.T) {
	got := fiber.Map{}
	parseProcMetrics(got, "/proc/stat", "cpu 10 2 3 80 5 1 4 5 2 1")
	parseProcMetrics(got, "/proc/meminfo", "MemTotal: 10 kB\nMemAvailable: 4 kB")
	parseProcMetrics(got, "/proc/net/dev", " lo: 1 0 0 0 0 0 0 0 4 0 0 0 0 0 0 0\n eth0: 12 0 0 0 0 0 0 0 24 0 0 0 0 0 0 0")
	parseProcMetrics(got, "/proc/diskstats", "8 0 sda 1 0 4 2 3 0 8 4 0 4 1\n8 1 sda1 0 0 -2 0 3 0 3 0 0 0 0")
	want := fiber.Map{"cpu_ticks": [2]uint64{110, 85}, "memory_total_bytes": uint64(10240), "memory_available_bytes": uint64(4096), "interfaces": map[string][2]uint64{"eth0": {12, 24}}, "disks": map[string][2]uint64{"sda": {2048, 4096}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("metrics: %#v", got)
	}
}
