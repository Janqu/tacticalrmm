package jobs

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestReportRenderingCompatibility(t *testing.T) {
	data, err := os.ReadFile("testdata/report_render.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Label, Name, SHA256 string
		Config              ReportRenderConfig
		Report              json.RawMessage
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, vector := range vectors {
		t.Run(vector.Label, func(t *testing.T) {
			output, err := RenderReport(vector.Name, vector.Config, vector.Report)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(output, "<script>") {
				t.Fatal("unescaped report value")
			}
			if got := fmt.Sprintf("%x", sha256.Sum256([]byte(output))); got != vector.SHA256 {
				t.Fatalf("HTML differs from compatibility fixture: got %s, want %s\n%s", got, vector.SHA256, output)
			}
		})
	}
}

func TestReportRenderingInvalidSnapshot(t *testing.T) {
	for _, raw := range []string{
		`{"generated_at":"invalid"}`,
		`{"topic":{"rows":[],"device_groups":[{"row_start":0,"row_count":1}]}}`,
		`{"topic":{"rows":[["short"]],"device_groups":[{"row_start":0,"row_count":1}]}}`,
		`{"topic":{"rows":[["a","b",null]],"device_groups":[{"row_start":0,"row_count":1}]}}`,
	} {
		if _, err := RenderReport("report", ReportRenderConfig{Sections: []string{"agents"}}, json.RawMessage(raw)); err == nil {
			t.Errorf("invalid snapshot accepted: %s", raw)
		}
	}
}
