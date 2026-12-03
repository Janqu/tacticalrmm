package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestBackupControlRescueRequiresHeaderAuthentication(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerBackupControl(app)
	base := "/qdt_backup/control/sites/11/recovery-tokens/"
	for _, target := range []string{"GET " + base, "POST " + base, "DELETE " + base + "00000000-0000-0000-0000-000000000001/"} {
		method, path, _ := strings.Cut(target, " ")
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Cookie", "sessionid=untrusted")
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 401 {
			t.Fatal(target, res.StatusCode)
		}
	}
}

func TestBackupControlRescueText(t *testing.T) {
	for in, want := range map[string]string{" a\tb\x00 ": "ab", "Müller / Köln": "Müller / Köln", "x\xff": "x"} {
		if got := backupControlRescueText(in); got != want {
			t.Fatalf("%q: %q", in, got)
		}
	}
	if got := backupControlRescueText(strings.Repeat("ü", 100)); len(got) != 120 {
		t.Fatal(len(got))
	}
}
