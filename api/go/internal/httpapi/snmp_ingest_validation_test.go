package httpapi

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestSNMPIngestValidation(t *testing.T) {
	file := os.Getenv("TRMM_SNMP_INGEST_VECTORS")
	if file == "" {
		t.Skip("Django generated vectors required")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Body           string
		Rows, Problems any
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	canonical := func(value any) any {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		var result any
		if err := json.Unmarshal(raw, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	for i, vector := range vectors {
		rows, problems := parseSNMPIngest([]byte(vector.Body))
		if !reflect.DeepEqual(canonical(rows), vector.Rows) || !reflect.DeepEqual(canonical(problems), vector.Problems) {
			t.Fatalf("vector %d %s\ngot rows=%v problems=%v\nwant rows=%v problems=%v", i, vector.Body, canonical(rows), problems, vector.Rows, vector.Problems)
		}
	}
}

func TestSNMPIngestValidationSafety(t *testing.T) {
	for _, body := range []string{
		`[{"id":1,"reachable":true,"metrics":{"bad\u0000name":1}}]`,
		`[{"id":1,"reachable":true,"switch_snapshot":{"ports":[{"index":1,"name":"bad\u0000name"}],"poe_ports":[],"poe_power":[],"incomplete":false}}]`,
		`[{"id":1,"reachable":true}] trailing`,
	} {
		if _, problems := parseSNMPIngest([]byte(body)); problems == nil {
			t.Fatalf("accepted unsafe input %s", body)
		}
	}
	rows, problems := parseSNMPIngest([]byte(`[{"id":1,"reachable":true,"metrics":{"z":1,"a":2,"z":3}}]`))
	if problems != nil || len(rows) != 1 || len(rows[0].Metrics) != 2 || rows[0].Metrics[0].Name != "z" || *rows[0].Metrics[0].Value != 3 || rows[0].Metrics[1].Name != "a" {
		t.Fatalf("lost metric order/dedup: %+v %v", rows, problems)
	}
}
