package httpapi

import (
	"encoding/json"
	"testing"
)

func TestArticleCustomerReleaseValidation(t *testing.T) {
	base := serviceRecord{Kind: "articles", SiteID: 1, Title: "Guide", Body: "Useful text", Status: "open", Priority: "normal"}
	valid := base
	if err := validateServiceRecord(&valid); err != nil || valid.PortalVisible || string(valid.PortalClientIDs) != "[]" {
		t.Fatalf("internal default: %+v %v", valid, err)
	}
	for _, ids := range []string{"[]", "null", "[1,1]", "[-1]", `"1"`} {
		candidate := base
		candidate.PortalVisible = true
		candidate.PortalClientIDs = json.RawMessage(ids)
		if err := validateServiceRecord(&candidate); err == nil {
			t.Fatalf("accepted unsafe customer selection %s", ids)
		}
	}
	valid = base
	valid.PortalVisible = true
	valid.PortalClientIDs = json.RawMessage(`[1,2]`)
	valid.ArticleSoftwareName = "  Acme App  "
	if err := validateServiceRecord(&valid); err != nil || valid.ArticleSoftwareName != "Acme App" {
		t.Fatalf("customer release: %+v %v", valid, err)
	}
}
