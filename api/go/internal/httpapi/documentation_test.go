package httpapi

import (
	"encoding/json"
	"fmt"
	"gorm.io/gorm"
	"testing"
)

func testArticleRevisions(t *testing.T, db *gorm.DB, call func(string, string, string, string, int) []byte) {
	t.Helper()
	var article serviceRecord
	json.Unmarshal(call("POST", "/desk/articles/", `{"site_id":1,"title":"Version one","body":"Original instructions","status":"open","priority":"normal","tags":[" VPN ","vpn","Windows"]}`, "limited", 201), &article)
	if string(article.Tags) != `["vpn","windows"]` {
		t.Fatalf("article tags not retained: %s", article.Tags)
	}
	path := fmt.Sprintf("/desk/articles/%d/", article.ID)
	var history struct {
		Results []articleRevision `json:"results"`
		HasMore bool              `json:"has_more"`
	}
	json.Unmarshal(call("GET", path+"revisions/", "", "limited", 200), &history)
	if len(history.Results) != 1 || history.Results[0].EditedBy != "tester" || history.Results[0].Body != "" {
		t.Fatalf("initial history: %+v", history)
	}
	article.Title = "Version two"
	article.Body = "New instructions"
	article.ExpectedVersion = 1
	payload, _ := json.Marshal(article)
	json.Unmarshal(call("PUT", path, string(payload), "limited", 200), &article)
	call("PUT", path, string(payload), "limited", 409)
	json.Unmarshal(call("GET", path+"revisions/", "", "limited", 200), &history)
	if len(history.Results) != 2 || history.Results[0].Version != 2 {
		t.Fatal("conflict created an extra revision")
	}
	var old articleRevision
	json.Unmarshal(call("GET", path+"revisions/1/", "", "limited", 200), &old)
	if old.Body != "Original instructions" || old.Title != "Version one" || old.RecordID != article.ID {
		t.Fatalf("snapshot changed: %+v", old)
	}
	// Restoring goes through the regular version check and creates a new head.
	article.Body = old.Body
	article.Title = old.Title
	article.ExpectedVersion = 2
	payload, _ = json.Marshal(article)
	call("PUT", path, string(payload), "readonly", 403)
	json.Unmarshal(call("PUT", path, string(payload), "limited", 200), &article)
	if article.Version != 3 {
		t.Fatal("restoration must create a new version")
	}
	json.Unmarshal(call("GET", path+"revisions/2/", "", "limited", 200), &old)
	if old.Body != "New instructions" {
		t.Fatal("restoring modified old snapshot")
	}
	call("GET", path+"revisions/999/", "", "limited", 404)
	call("GET", path+"revisions/?page=bad", "", "limited", 400)
	call("GET", path+"revisions/", "", "installer", 403)
	call("GET", path+"revisions/", "", "agent", 403)
	var hidden serviceRecord
	json.Unmarshal(call("POST", "/desk/articles/", `{"site_id":2,"title":"Hidden","body":"Private","status":"open","priority":"normal","tags":["secret"]}`, "admin", 201), &hidden)
	call("GET", fmt.Sprintf("/desk/articles/%d/revisions/", hidden.ID), "", "limited", 404)
	call("GET", fmt.Sprintf("/desk/articles/%d/revisions/1/", hidden.ID), "", "limited", 404)
	call("GET", fmt.Sprintf("/desk/tickets/%d/revisions/", article.ID), "", "limited", 404)
	var list struct {
		Results []serviceRecord `json:"results"`
	}
	json.Unmarshal(call("GET", "/desk/articles/?tag=VPN", "", "limited", 200), &list)
	if len(list.Results) != 1 || list.Results[0].ID != article.ID {
		t.Fatal("tag filter is not exact and scoped")
	}
	json.Unmarshal(call("GET", "/desk/articles/?search=windows", "", "limited", 200), &list)
	if len(list.Results) != 1 || list.Results[0].ID != article.ID {
		t.Fatal("tags missing from search")
	}
	json.Unmarshal(call("GET", "/desk/articles/?tag=secret", "", "limited", 200), &list)
	if len(list.Results) != 0 {
		t.Fatal("hidden tag search leaked an article")
	}
	call("GET", "/desk/articles/?tag=bad%20tag", "", "limited", 400)
	// Updating a legacy article captures its previous head without inventing an editor.
	if err := db.Exec("DELETE FROM go_service_article_revision WHERE record_id=?", article.ID).Error; err != nil {
		t.Fatal(err)
	}
	article.ExpectedVersion = article.Version
	article.Body = "After legacy import"
	payload, _ = json.Marshal(article)
	call("PUT", path, string(payload), "limited", 200)
	json.Unmarshal(call("GET", path+"revisions/3/", "", "limited", 200), &old)
	if old.EditedBy != "" || old.Body != "Original instructions" {
		t.Fatal("legacy head was lost or attributed to an unknown editor")
	}
}
