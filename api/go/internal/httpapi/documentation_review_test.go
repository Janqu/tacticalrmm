package httpapi

import (
	"os"
	"strings"
	"testing"
)

func articleReviewFixture(t *testing.T) string {
	t.Helper()
	b, e := os.ReadFile("testdata/documentation_review.json")
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func TestArticleReviewContent(t *testing.T) {
	valid := articleReviewFixture(t)
	r := serviceRecord{Kind: "articles", BodyFormat: "tiptap", Body: valid}
	if e := validateArticleContent(&r); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(r.BodyText, "Quelle zur Betriebsanleitung") {
		t.Fatal("footnote missing from searchable text")
	}
	for _, bad := range []string{
		strings.Replace(valid, `"commentId": "c1"`, `"commentId": "missing"`, 1),
		strings.Replace(valid, `"noteText": "Quelle zur Betriebsanleitung\nStand Oktober 2026"`, `"noteText": ""`, 1),
		strings.Replace(valid, `"parentId": "c1"`, `"parentId": "c2"`, 1),
		strings.Replace(valid, `"resolved": true`, `"resolved": "yes"`, 1),
		strings.Replace(valid, `"date": "2026-10-29T10:00:00.000Z"`, `"date": "invalid"`, 1),
		strings.Replace(valid, `"columns": 2`, `"columns": 20`, 1),
		strings.Replace(valid, `"paperSize": "Letter"`, `"paperSize": "<script>"`, 1),
		strings.Replace(valid, `"marginLeft": 700`, `"marginLeft": 10000`, 1),
		strings.Replace(valid, `"breakType": "continuous"`, `"breakType": "evil"`, 1),
		strings.Replace(valid, `"marginTop": null`, `"marginTop": "200"`, 1),
		strings.Replace(valid, `"id": "orphan"`, `"id": "c1"`, 1),
		strings.Replace(valid, `"noteId": "n1"`, `"noteId": "../secret"`, 1),
	} {
		r.Body = bad
		if validateArticleContent(&r) == nil {
			t.Fatal("invalid review document accepted")
		}
	}
}
