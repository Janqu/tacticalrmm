package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestBackupControlFleetLoadFiltersForeignDevices(t *testing.T) {
	answers := map[string]string{
		"/v1/identity": `{"tenant":"a","role":"operator"}`,
		"/v1/profiles": `[{"id":"p1","name":"Own","agent_id":"own"},{"id":"p2","name":"Secret","agent_id":"other"}]`,
		"/v1/runs":     `[{"id":1,"agent_id":"own","profile_snapshot":{"agent_id":"own"}},{"id":2,"agent_id":"other","profile_snapshot":{"agent_id":"other"}}]`,
		"/v1/alerts":   `[{"kind":"backup_failed","profile_id":"p1","message":"x"},{"kind":"backup_failed","profile_id":"p2"},{"kind":"backup_failed","profile_id":"gone"}]`,
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := answers[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	defer upstream.Close()
	client := &backupControlClient{client: upstream.Client(), origin: upstream.URL, token: "t", tenant: "a"}
	var site backupControlFleetSite
	if err := backupControlFleetLoad(context.Background(), client, map[string]bool{"own": true}, &site); err != nil {
		t.Fatal(err)
	}
	if site.State != "ok" || len(site.Profiles) != 1 || len(site.Runs) != 1 || len(site.Alerts) != 1 || site.Alerts[0].ProfileName != "Own" || site.Alerts[0].AgentID != "own" {
		t.Fatalf("%+v", site)
	}
	// A wrong tenant or a missing endpoint must not look like an empty, healthy site.
	for path, body := range map[string]string{"/v1/identity": `{"tenant":"b","role":"operator"}`, "/v1/alerts": ""} {
		old := answers[path]
		if answers[path] = body; body == "" {
			delete(answers, path)
		}
		var failed backupControlFleetSite
		if err := backupControlFleetLoad(context.Background(), client, map[string]bool{"own": true}, &failed); err == nil || failed.State == "ok" || len(failed.Profiles) != 0 {
			t.Fatalf("%s: %+v", path, failed)
		}
		answers[path] = old
	}
}

func TestBackupControlHealthValidation(t *testing.T) {
	s := &Server{}
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Put("/policy/", s.backupControlVerifyPolicy)
	for _, body := range []string{`{"interval_seconds":86399,"enabled":true}`, `{"interval_seconds":31536001,"enabled":true}`, `{"interval_seconds":86400}`, `{"interval_seconds":86400,"enabled":true,"x":1}`} {
		res, err := app.Test(httptest.NewRequest("PUT", "/policy/", strings.NewReader(body)))
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != 400 {
			t.Fatal(body, res.StatusCode)
		}
	}
	guarded := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	s.registerBackupControl(guarded)
	res, err := guarded.Test(httptest.NewRequest("GET", "/qdt_backup/control/fleet/", nil))
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatal(res.StatusCode)
	}
}

func TestBackupControlSystemImageCapability(t *testing.T) {
	for _, tc := range []struct {
		source string
		all    bool
		want   string
	}{{"image://windows/system", true, "windows_system_image"}, {"image://windows/vol-C", false, ""}, {"image://windows/systemstate", false, "windows_system_state"}, {"image://windows/systemstate", true, "windows_system_state"}, {"image://linux/system", true, "linux_system_image"}, {"image://lvm/a", true, ""}} {
		if got := backupControlSystemCapability(tc.source, tc.all); got != tc.want {
			t.Fatal(tc.source, got)
		}
	}
}
