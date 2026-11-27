package httpapi

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestArticleRichContentValidation(t *testing.T) {
	valid := `{"type":"doc","content":[{"type":"heading","attrs":{"level":1,"textAlign":"center"},"content":[{"type":"text","text":"Anleitung"}]},{"type":"paragraph","content":[{"type":"text","text":"Sicherer Text","marks":[{"type":"bold"},{"type":"textStyle","attrs":{"fontFamily":"Arial","fontSize":"12pt","color":"#123456"}}]}]}]}`
	r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: valid}
	if err := validateArticleContent(&r); err != nil || !strings.Contains(r.BodyText, "Sicherer Text") {
		t.Fatalf("valid rich text rejected: %v", err)
	}
	for _, bad := range []string{
		`{"type":"doc","content":[{"type":"script","text":"alert(1)"}]}`,
		`{"type":"doc","content":[{"type":"image","attrs":{"src":"https://external.test/pixel.png"}}]}`,
		`{"type":"doc","content":[{"type":"paragraph"}]}`,
		strings.Replace(valid, `"#123456"`, `"url(javascript:alert(1))"`, 1),
		strings.Replace(valid, `"textAlign":"center"`, `"onclick":"alert(1)"`, 1),
		`{"type":"doc","content":[{"type":"paragraph","content":[{"type":"text","text":"Click","marks":[{"type":"link","attrs":{"href":"javascript:alert(1)"}}]}]}]}`,
	} {
		r.Body = bad
		if validateArticleContent(&r) == nil {
			t.Fatal("unsafe document accepted: " + bad)
		}
	}
	r.Kind = "tickets"
	r.Body = valid
	if validateArticleContent(&r) == nil {
		t.Fatal("rich content accepted for a ticket")
	}
}

func TestArticleWordLayoutValidation(t *testing.T) {
	valid := `{"type":"doc","attrs":{"pageOrientation":"landscape","pageMargins":"narrow","headerText":"QDT Anleitung","footerText":"Intern","pageNumbers":true,"exportTitle":false},"content":[{"type":"paragraph","attrs":{"indent":2,"spaceBefore":12,"spaceAfter":18,"paragraphLineHeight":"1.5"},"content":[{"type":"text","text":"H"},{"type":"text","text":"2","marks":[{"type":"subscript"}]}]},{"type":"pageBreak"},{"type":"paragraph","content":[{"type":"text","text":"Seite zwei"}]}]}`
	r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: valid}
	if err := validateArticleContent(&r); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{strings.Replace(valid, `"narrow"`, `"url(evil)"`, 1), strings.Replace(valid, `"indent":2`, `"indent":99`, 1), strings.Replace(valid, `"spaceAfter":18`, `"spaceAfter":9999`, 1), strings.Replace(valid, `"paragraphLineHeight":"1.5"`, `"paragraphLineHeight":"javascript"`, 1)} {
		r.Body = bad
		if validateArticleContent(&r) == nil {
			t.Fatal("invalid layout accepted")
		}
	}
}

func testRichArticle(t *testing.T, call func(string, string, string, string, int) []byte) {
	t.Helper()
	var saved serviceRecord
	payload := `{"site_id":1,"title":"Word article","body_format":"tiptap","body":"{\"type\":\"doc\",\"content\":[{\"type\":\"paragraph\",\"content\":[{\"type\":\"text\",\"text\":\"Find rich needle\",\"marks\":[{\"type\":\"bold\"}]}]}]}","status":"open","priority":"normal"}`
	json.Unmarshal(call("POST", "/desk/articles/", payload, "limited", 201), &saved)
	if saved.BodyFormat != "tiptap" {
		t.Fatal("format not returned")
	}
	var list struct {
		Results []serviceRecord `json:"results"`
	}
	json.Unmarshal(call("GET", "/desk/articles/?search=rich%20needle", "", "limited", 200), &list)
	if len(list.Results) != 1 || !strings.Contains(list.Results[0].Excerpt, "Find rich needle") || strings.Contains(list.Results[0].Excerpt, "type") {
		t.Fatal("rich search/excerpt incorrect")
	}
	var revision articleRevision
	path := "/desk/articles/" + fmt.Sprint(saved.ID) + "/revisions/1/"
	json.Unmarshal(call("GET", path, "", "limited", 200), &revision)
	if revision.BodyFormat != "tiptap" || !strings.Contains(revision.Body, "Find rich needle") {
		t.Fatal("format missing from snapshot")
	}
	saved.ExpectedVersion = saved.Version
	saved.Body = `{"type":"doc","attrs":{"pageOrientation":"landscape","pageMargins":"narrow","headerText":"QDT Anleitung","footerText":"Intern","pageNumbers":true,"exportTitle":false},"content":[{"type":"paragraph","attrs":{"paragraphLineHeight":"1.5","spaceAfter":12,"indent":1},"content":[{"type":"text","text":"Find rich needle"}]},{"type":"pageBreak"},{"type":"paragraph","content":[{"type":"text","text":"Weiter"}]}]}`
	updated, _ := json.Marshal(saved)
	recordPath := "/desk/articles/" + fmt.Sprint(saved.ID) + "/"
	json.Unmarshal(call("PUT", recordPath, string(updated), "limited", 200), &saved)
	json.Unmarshal(call("GET", recordPath+"revisions/2/", "", "limited", 200), &revision)
	if !strings.Contains(revision.Body, "QDT Anleitung") || !strings.Contains(revision.Body, `"exportTitle":false`) || !strings.Contains(revision.Body, "landscape") || !strings.Contains(revision.Body, "pageBreak") {
		t.Fatal("page layout missing from revision")
	}
	saved.ExpectedVersion = saved.Version
	saved.Body = articleReviewFixture(t)
	updated, _ = json.Marshal(saved)
	json.Unmarshal(call("PUT", recordPath, string(updated), "limited", 200), &saved)
	json.Unmarshal(call("GET", recordPath+"revisions/3/", "", "limited", 200), &revision)
	for _, value := range []string{"footnote", "sectionBreak", "articleComment", "Bitte die Quelle prüfen.", `"resolved":true`, `"columns":2`} {
		if !strings.Contains(revision.Body, value) {
			t.Fatal("review data missing from revision", value)
		}
	}
	saved.ExpectedVersion = saved.Version
	source, err := os.ReadFile("testdata/documentation_formatted_note.json")
	if err != nil {
		t.Fatal(err)
	}
	saved.Body = string(source)
	updated, _ = json.Marshal(saved)
	json.Unmarshal(call("PUT", recordPath, string(updated), "limited", 200), &saved)
	json.Unmarshal(call("GET", recordPath+"revisions/4/", "", "limited", 200), &revision)
	for _, value := range []string{"noteContent", "Wichtige Quelle", "10.5pt", "https://example.com/quelle", "bulletList"} {
		if !strings.Contains(revision.Body, value) {
			t.Fatal("formatted footnote missing from revision", value)
		}
	}
}

func TestArticleWordHeaderValidation(t *testing.T) {
	for _, attrs := range []string{`"headerText":123`, `"headerText":"line\nline"`, `"footerText":"` + strings.Repeat("x", 201) + `"`, `"pageNumbers":"yes"`, `"exportTitle":1`} {
		r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: `{"type":"doc","attrs":{` + attrs + `},"content":[{"type":"paragraph","content":[{"type":"text","text":"text"}]}]}`}
		if validateArticleContent(&r) == nil {
			t.Fatal("invalid header accepted", attrs)
		}
	}
}
