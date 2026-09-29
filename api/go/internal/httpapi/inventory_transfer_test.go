package httpapi

import (
	"bytes"
	"testing"
)

func TestInventoryCSVRow(t *testing.T) {
	var output bytes.Buffer
	inventoryCSVRow(&output, []string{"=A1", "  @test", "normal", "a;b", " leading", "a\rb\nc", `a"b`, "\tvalue", ""})
	expected := "'=A1;'  @test;normal;\"a;b\"; leading;\"a\rb\nc\";\"a\"\"b\";'\tvalue;\r\n"
	if output.String() != expected {
		t.Fatalf("got %q, want %q", output.String(), expected)
	}
}
