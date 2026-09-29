package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
)

func TestPushTokensRequireAuthentication(t *testing.T) {
	app := New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Config{})
	for _, method := range []string{"POST", "DELETE"} {
		response, err := app.Test(httptest.NewRequest(method, "/agents/push-token/", nil))
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != 401 {
			t.Fatalf("%s: got %d, want 401", method, response.StatusCode)
		}
	}
}

func TestPushTokenStringsPreserveIdentity(t *testing.T) {
	value, err := pushTokenString(json.RawMessage(`"  é  "`), "token", 5)
	if err != nil || value != "  é  " {
		t.Fatalf("token changed: %q, %v", value, err)
	}
	for _, raw := range []string{`null`, `true`, `123`, `[]`, `"abcdef"`, `"a\u0000b"`} {
		if _, err := pushTokenString(json.RawMessage(raw), "token", 5); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
