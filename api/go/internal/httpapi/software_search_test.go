package httpapi

import (
	"testing"

	"github.com/gofiber/fiber/v3"
)

// Fleet software search orders versions numerically and flags installs older
// than the newest one seen for the same product.
func TestSoftwareSearchResult(t *testing.T) {
	if compareVersions("15.9.4", "15.10") >= 0 || compareVersions("15.10", "15.10.0") >= 0 || compareVersions("", "1") >= 0 || compareVersions("2.0 beta", "2.0") != 0 {
		t.Fatal("version order wrong")
	}
	out := softwareSearchResult("teamviewer", []softwareMatch{
		{Hostname: "b", Name: "TeamViewer", Version: "15.61.3"},
		{Hostname: "a", Name: "TeamViewer", Version: "15.9.4"},
		{Hostname: "c", Name: "TeamViewer Host", Version: "12.0"},
	}, false)
	matches := out["matches"].([]softwareMatch)
	if matches[0].Hostname != "a" || !matches[0].Outdated || matches[1].Outdated || matches[2].Outdated {
		t.Fatalf("matches %+v", matches)
	}
	products := out["products"].([]fiber.Map)
	if products[0]["newest_version"] != "15.61.3" || products[0]["outdated"] != 1 {
		t.Fatalf("products %+v", products)
	}
}
