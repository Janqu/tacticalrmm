package httpapi

import (
	"encoding/json"
	"fmt"
	"testing"

	"gorm.io/gorm"
)

func testServiceCommentHistoryPostgres(t *testing.T, db *gorm.DB, call func(string, string, string, string, int) []byte, path, hiddenPath string, recordID, hiddenID int64) {
	t.Helper()
	t.Run("comment history", func(t *testing.T) {
		if err := db.Exec(`INSERT INTO go_service_comment(record_id,body,author,public)
			SELECT ?, 'Verlauf äöü ' || n, 'tester', n%2=0 FROM generate_series(1,401) n`, recordID).Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec(`INSERT INTO go_service_comment(record_id,body,author) VALUES(?,'Hidden history','tester')`, hiddenID).Error; err != nil {
			t.Fatal(err)
		}
		var all []serviceComment
		if err := db.Table("go_service_comment").Where("record_id=?", recordID).Order("id DESC").Find(&all).Error; err != nil {
			t.Fatal(err)
		}
		read := func(url string) ([]serviceComment, bool) {
			t.Helper()
			var page struct {
				Comments []serviceComment `json:"comments"`
				More     bool             `json:"comments_has_more"`
			}
			if err := json.Unmarshal(call("GET", url, "", "limited", 200), &page); err != nil {
				t.Fatal(err)
			}
			if page.Comments == nil {
				t.Fatal("comments must be a JSON array")
			}
			return page.Comments, page.More
		}
		first, more := read(path)
		if len(first) != 200 || !more {
			t.Fatalf("first page: %d comments, more=%t", len(first), more)
		}
		// A new reply between pages must not shift the older history.
		if err := db.Exec(`INSERT INTO go_service_comment(record_id,body,author) VALUES(?,'New reply','tester')`, recordID).Error; err != nil {
			t.Fatal(err)
		}
		got := first
		for more {
			page, next := read(fmt.Sprintf("%s?comments_before=%d", path, got[len(got)-1].ID))
			if len(page) == 0 || len(page) > 200 || len(got) > len(all) {
				t.Fatalf("invalid pagination: %d comments", len(page))
			}
			got = append(got, page...)
			more = next
		}
		if len(got) != len(all) {
			t.Fatalf("history length: %d, want %d", len(got), len(all))
		}
		for i := range all {
			if got[i] != all[i] {
				t.Fatalf("history entry %d changed or crossed ticket scope", i)
			}
		}
		exact, more := read(fmt.Sprintf("%s?comments_before=%d", path, all[len(all)-201].ID))
		if len(exact) != 200 || more {
			t.Fatalf("exact page boundary: %d comments, more=%t", len(exact), more)
		}
		empty, more := read(path + "?comments_before=1")
		if len(empty) != 0 || more {
			t.Fatal("empty page should end pagination")
		}
		for _, cursor := range []string{"0", "-1", "bad", "1.5", "9223372036854775808"} {
			call("GET", path+"?comments_before="+cursor, "", "limited", 400)
		}
		call("GET", hiddenPath+"?comments_before=999999", "", "limited", 404)
		call("GET", path+"?site=2&comments_before=999999", "", "limited", 404)
		call("GET", path+"?comments_before=999999", "", "readonly", 200)
		for _, actor := range []string{"installer", "agent"} {
			call("GET", path+"?comments_before=999999", "", actor, 403)
		}
	})
}
