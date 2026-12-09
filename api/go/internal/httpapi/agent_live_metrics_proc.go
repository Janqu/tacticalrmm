package httpapi

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) linuxMetrics(ctx context.Context, id string) fiber.Map {
	paths := []string{"/proc/stat", "/proc/meminfo", "/proc/net/dev", "/proc/diskstats"}
	type result struct{ path, content string }
	results := make(chan result, len(paths))
	for _, path := range paths {
		go func() {
			reply, err := s.NATS.Request(ctx, id, map[string]any{"func": "file_read", "payload": map[string]string{"path": path}}, 3*time.Second)
			_, _, data, _ := fileReadResponse(reply, err)
			results <- result{path, string(data)}
		}()
	}
	sample := fiber.Map{}
	for range paths {
		r := <-results
		parseProcMetrics(sample, r.path, r.content)
	}
	if len(sample) > 0 {
		sample["sampled_at"] = time.Now().UTC().Format(time.RFC3339Nano)
	}
	return sample
}

func metricCounter(field string, unit uint64) (uint64, bool) {
	n, err := strconv.ParseUint(field, 10, 64)
	return n * unit, err == nil && n <= ((1<<53)-1)/unit
}

func parseProcMetrics(sample fiber.Map, path, content string) {
	pairs := map[string][2]uint64{}
	for line := range strings.SplitSeq(content, "\n") {
		f := strings.Fields(line)
		switch path {
		case "/proc/stat":
			if len(f) < 9 || f[0] != "cpu" {
				continue
			}
			var total, idle uint64
			for i, field := range f[1:9] {
				n, ok := metricCounter(field, 1)
				if !ok {
					return
				}
				total += n
				if i == 3 || i == 4 {
					idle += n
				}
			}
			if total > 0 && total < 1<<53 {
				sample["cpu_ticks"] = [2]uint64{total, idle}
			}
			return
		case "/proc/meminfo":
			if len(f) != 3 || f[2] != "kB" {
				continue
			}
			n, ok := metricCounter(f[1], 1024)
			if !ok {
				continue
			}
			switch f[0] {
			case "MemTotal:":
				sample["memory_total_bytes"] = n
			case "MemAvailable:":
				sample["memory_available_bytes"] = n
			}
		case "/proc/net/dev":
			if len(f) != 17 || !strings.HasSuffix(f[0], ":") || f[0] == "lo:" {
				continue
			}
			rx, a := metricCounter(f[1], 1)
			tx, b := metricCounter(f[9], 1)
			if a && b {
				pairs[strings.TrimSuffix(f[0], ":")] = [2]uint64{rx, tx}
			}
		case "/proc/diskstats":
			if len(f) < 14 || strings.HasPrefix(f[2], "loop") || strings.HasPrefix(f[2], "ram") {
				continue
			}
			read, a := metricCounter(f[5], 512)
			written, b := metricCounter(f[9], 512)
			if a && b {
				pairs[f[2]] = [2]uint64{read, written}
			}
		}
	}
	if len(pairs) > 0 {
		if path == "/proc/net/dev" {
			sample["interfaces"] = pairs
		} else {
			sample["disks"] = pairs
		}
	}
}
