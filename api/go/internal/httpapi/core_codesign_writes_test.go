package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCodeSignWritesPostgres(t *testing.T) {
	f := newAgentWritesFixture(t)
	var requests []map[string]string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		if r.URL.Path != "/api/v2/checktoken" || r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&body) != nil {
			t.Errorf("unexpected request %s %s", r.URL.Path, r.Header.Get("Content-Type"))
		}
		requests = append(requests, body)
		switch body["token"][len(body["token"])-2:] {
		case "01", "a}":
			w.WriteHeader(200)
		case "02":
			w.WriteHeader(401)
			w.Write([]byte(`{"ret":"Token expired"}`))
		case "03":
			w.WriteHeader(500)
			w.Write([]byte(`{"ret":"down"}`))
		case "04":
			w.WriteHeader(503)
			w.Write([]byte(`maintenance`))
		default:
			w.WriteHeader(400)
			w.Write([]byte(`not json`))
		}
	}))
	defer service.Close()
	t.Setenv("AGENT_BASE_URL", service.URL+"/")
	f.s.AgentAPIURL = "https://rmm.example.test/api"
	f.s.registerCodeSignWrites(f.app)
	path, uuid := "/core/codesign/", "00000000-0000-0000-0000-0000000000"

	f.call("PATCH", path, "scoped-key", `{"token":"x"}`, 403)
	f.call("POST", path, "scoped-key", ``, 403)
	f.exec("UPDATE accounts_role SET can_code_sign=true")
	if got := f.call("POST", path, "scoped-key", ``, 400); got != `"Invalid token"` || len(requests) != 0 {
		t.Fatal("missing token must not reach the service", got)
	}
	if got := f.call("PATCH", path, "scoped-key", `{"token":"not-a-uuid"}`, 400); got != `"Invalid token format."` {
		t.Fatal(got)
	}
	f.call("PATCH", path, "scoped-key", `{}`, 500)
	f.call("PATCH", path, "scoped-key", `{"token":5}`, 500)
	for suffix, want := range map[string]string{"02": `"Token expired"`, "03": `"down"`, "04": `"Something went wrong"`} {
		if got := f.call("PATCH", path, "scoped-key", `{"token":"`+uuid+suffix+`"}`, 400); got != want {
			t.Fatal(suffix, got)
		}
	}
	f.call("PATCH", path, "scoped-key", `{"token":"`+uuid+`05"}`, 500)
	if f.count("core_codesigntoken", "true") != 0 {
		t.Fatal("rejected token stored")
	}
	if got := f.call("PATCH", path, "scoped-key", `{"token":" {`+strings.ToUpper(uuid)+`0A} "}`, 200); got != `"Token was saved"` {
		t.Fatal(got)
	}
	last := requests[len(requests)-1]
	if last["token"] != "{"+uuid+"0a}" || last["api"] != "rmm.example.test" {
		t.Fatalf("service request %v", last)
	}
	f.call("PATCH", path, "scoped-key", `{"token":"`+uuid+`01"}`, 200)
	if f.count("core_codesigntoken", "token = ?", uuid+"01") != 1 || f.count("core_codesigntoken", "true") != 1 || f.count("logs_auditlog", "true") != 0 {
		t.Fatal("token not replaced in place")
	}
	// A valid token is confirmed, but no upstream code-signed update is dispatched.
	f.call("POST", path, "scoped-key", ``, 501)
	f.exec("UPDATE core_codesigntoken SET token = ?", uuid+"02")
	if got := f.call("POST", path, "scoped-key", ``, 400); got != `"Invalid token"` {
		t.Fatal(got)
	}
	service.Close()
	if got := f.call("PATCH", path, "scoped-key", `{"token":"`+uuid+`01"}`, 400); got != `"Unable to contact the code signing service."` {
		t.Fatal(got)
	}
}
