package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestBackupProfileValidation(t *testing.T) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"agent":"agent-1","name":"Docs","paths":["/srv/docs"],"excludes":["*.tmp"],"retention_days":30,"chunk_bytes":8388608}`), &input); err != nil {
		t.Fatal(err)
	}
	values, problems := backupProfileValues(input, true)
	if len(problems) > 0 || string(values["paths"].(json.RawMessage)) != `["/srv/docs"]` {
		t.Fatalf("valid profile rejected: %#v %#v", values, problems)
	}
	input["paths"] = json.RawMessage(`[]`)
	_, problems = backupProfileValues(input, true)
	if problems["paths"][0] != "Mindestens ein Pfad ist erforderlich." {
		t.Fatalf("empty paths accepted: %#v", problems)
	}
	input["paths"] = json.RawMessage(`[" /bad"]`)
	_, problems = backupProfileValues(input, true)
	if problems["paths"][0] != "Pfade benötigen 1-1000 Zeichen ohne äußere Leerzeichen." {
		t.Fatalf("bad path accepted: %#v", problems)
	}
	input["paths"] = json.RawMessage(`["/srv/docs"]`)
	input["schedule"] = json.RawMessage(`"cron * * * *"`)
	_, problems = backupProfileValues(input, true)
	if len(problems["schedule"]) == 0 {
		t.Fatalf("bad schedule accepted: %#v", problems)
	}
	input["schedule"] = json.RawMessage(`"daily 02:00"`)
	_, problems = backupProfileValues(input, true)
	if len(problems) > 0 {
		t.Fatalf("valid schedule rejected: %#v", problems)
	}
	input["chunk_bytes"] = json.RawMessage(`11534336`)
	_, problems = backupProfileValues(input, true)
	if len(problems["chunk_bytes"]) == 0 {
		t.Fatalf("oversized chunk accepted: %#v", problems)
	}
}

func TestBackupRunUpdateValidation(t *testing.T) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"id":42,"status":"canceled","snapshot_id":"snap","bytes_uploaded":10,"files":2}`), &input); err != nil {
		t.Fatal(err)
	}
	values, problems := backupRunUpdateValues(input)
	if len(problems) > 0 || values["id"].(int64) != 42 || values["status"] != "canceled" {
		t.Fatalf("valid update rejected: %#v %#v", values, problems)
	}
	input["status"] = json.RawMessage(`"deleted"`)
	_, problems = backupRunUpdateValues(input)
	if len(problems["status"]) == 0 {
		t.Fatalf("bad status accepted: %#v", problems)
	}
}

func TestBackupRunIsActiveStatus(t *testing.T) {
	for _, status := range []string{"queued", "running"} {
		if !backupRunIsActiveStatus(status) {
			t.Fatalf("%s should be active", status)
		}
	}
	for _, status := range []string{"success", "failed", ""} {
		if backupRunIsActiveStatus(status) {
			t.Fatalf("%s should not be active", status)
		}
	}
}

func TestBackupStaleRunCutoff(t *testing.T) {
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.FixedZone("CEST", 2*60*60))
	got := backupStaleRunCutoff(now)
	want := now.UTC().Add(-backupActiveMaxAge)
	if !got.Equal(want) {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestBackupRunLimit(t *testing.T) {
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		return c.JSON(backupRunLimit(c))
	})
	cases := map[string]int{
		"/":             100,
		"/?limit=nope":  100,
		"/?limit=20":    20,
		"/?limit=99999": 500,
	}
	for path, want := range cases {
		res, err := app.Test(httptest.NewRequest("GET", path, nil))
		if err != nil {
			t.Fatal(err)
		}
		var got int
		if err := json.NewDecoder(res.Body).Decode(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s: got %d want %d", path, got, want)
		}
	}
}

func TestBackupBlobValidation(t *testing.T) {
	if !backupBlobPattern.MatchString("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef") {
		t.Fatal("valid blob id rejected")
	}
	for _, id := range []string{"", "x123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "0123"} {
		if backupBlobPattern.MatchString(id) {
			t.Fatalf("invalid blob id accepted: %q", id)
		}
	}
}
