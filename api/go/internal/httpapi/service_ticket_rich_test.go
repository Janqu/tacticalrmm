package httpapi

import (
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/servicemail"
)

func TestTicketRichCommentValidation(t *testing.T) {
	got, err := normalizeTicketComment(servicemail.RichPrefix + `<p>Hallo <strong>Team</strong></p><ul><li>Prüfung</li></ul>`)
	if err != nil || got != servicemail.RichPrefix+`<p>Hallo <strong>Team</strong></p><ul><li>Prüfung</li></ul>` {
		t.Fatalf("valid formatted comment rejected: %q, %v", got, err)
	}
	for _, body := range []string{
		servicemail.RichPrefix + `<p><script>alert(1)</script></p>`,
		servicemail.RichPrefix + `<p onclick="run()">Text</p>`,
		servicemail.RichPrefix + `<a href="javascript:run()">Text</a>`,
		servicemail.RichPrefix + `<p></p>`,
		servicemail.RichPrefix + `<p>` + strings.Repeat("x", 10001) + `</p>`,
	} {
		if _, err := normalizeTicketComment(body); err == nil {
			t.Fatalf("unsafe rich comment accepted: %q", body[:min(len(body), 80)])
		}
	}
}
