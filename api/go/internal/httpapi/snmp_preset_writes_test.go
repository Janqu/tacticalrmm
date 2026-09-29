package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestSNMPPresetWritesRequireAuthentication(t *testing.T) {
	s := &Server{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerSNMPPresetWrites(app)
	for _, tc := range []struct{ method, path string }{{"POST", "/qdt_snmp/presets/"}, {"DELETE", "/qdt_snmp/presets/1/"}} {
		response, err := app.Test(httptest.NewRequest(tc.method, tc.path, nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 401 {
			t.Fatalf("%s=%d", tc.method, response.StatusCode)
		}
	}
}

func TestSNMPPresetValidation(t *testing.T) {
	for _, tc := range []struct{ field, raw, want string }{
		{"metric_map", `{"first":{"bad":1},"second":{}}`, "first: unknown keys ['bad'], allowed are ['max_oid', 'oid', 'scale']"},
		{"metric_map", `{"first":{},"second":{"oid":"1.2"},"first":{"oid":"1.2"}}`, ""},
		{"metric_map", `{"x":{"oid":"١.٢","scale":0}}`, ""},
		{"thresholds", `{"x":{"warning":2,"error":3}}`, "x: error must be beyond the warning threshold."},
		{"thresholds", `{"x":{"warning":1e999}}`, "x: warning must be a finite number"},
		{"thresholds", `{"x":{"warning":20,"direction":null}}`, "x: direction must be below or above"},
	} {
		if got := validateSNMPPresetMetrics(json.RawMessage(tc.raw), tc.field); got != tc.want {
			t.Errorf("%s: %q want %q", tc.raw, got, tc.want)
		}
	}
	var input map[string]json.RawMessage
	json.Unmarshal([]byte(`{"name":" Preset ","device_type":"nas","id":999,"created_time":"bad"}`), &input)
	row, err := parseSNMPPreset(input)
	if err != nil || row.ID != 0 || row.Name != "Preset" || string(row.MetricMap) != "{}" {
		t.Fatalf("readonly/defaults: %+v %v", row, err)
	}
	_, err = parseSNMPPreset(map[string]json.RawMessage{})
	if fields, ok := err.(validationError); !ok || len(fields) != 2 {
		t.Fatalf("missing fields not aggregated: %v", err)
	}
}

func TestSNMPPresetDeepChoiceError(t *testing.T) {
	raw := json.RawMessage(strings.Repeat("[", 1000) + `"nested"` + strings.Repeat("]", 1000))
	_, err := parseSNMPPreset(map[string]json.RawMessage{"name": json.RawMessage(`"Preset"`), "device_type": raw})
	fields, ok := err.(validationError)
	if !ok || len(fields["device_type"]) != 1 || !strings.Contains(fields["device_type"][0], "<value too deeply nested>") || len(fields["device_type"][0]) > 200 {
		t.Fatalf("unbounded choice error: %v", err)
	}
}
