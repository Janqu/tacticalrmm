package httpapi

import (
	"strings"
	"testing"
)

func TestNormalizeFilterDomains(t *testing.T) {
	got, err := normalizeFilterDomains(" B.Example.\na.example\nb.example ")
	if err != nil || got != "a.example\nb.example" {
		t.Fatal(got, err)
	}
	for _, invalid := range []string{"127.0.0.1", "bad.rpz-ip", "*.example.com", "a..example", "a.example\n$ORIGIN", strings.Repeat("a.example\n", 65)} {
		if _, err := normalizeFilterDomains(invalid); err == nil {
			t.Errorf("accepted %q", invalid)
		}
	}
	if got, err := normalizeFilterDomains(""); got != "" || err != nil {
		t.Fatal(got, err)
	}
}
