package httpapi

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Expected values below were produced by requests 2.x / CPython 3.12.

func TestRequoteURI(t *testing.T) {
	for in, want := range map[string]string{
		"https://x.example/a b?q=ä&r=%41%7e%2F": "https://x.example/a%20b?q=%C3%A4&r=A~%2F",
		"http://h/%zz":                          "http://h/%25zz",
		"http://h/%4":                           "http://h/%4",
		`http://h/{{x}}|<>"`:                    "http://h/%7B%7Bx%7D%7D%7C%3C%3E%22",
		"http://h/%e9%E9":                       "http://h/%e9%E9",
	} {
		if got := requoteURI(in); got != want {
			t.Errorf("requoteURI(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWebhookBodyRoundTrip(t *testing.T) {
	for in, want := range map[string]string{
		`{"b": 1, "a": "é", "b": 2.50}`:                `{"b": 2.5, "a": "\u00e9"}`,
		`not json \x`:                                  `"not json \\\\x"`,
		`{"p": "C:\Users\x"}`:                          `{"p": "C:\\Users\\x"}`,
		"{\"t\": \"a\tb\nc\"}":                         `{"t": "a\tb\nc"}`,
		`[1e400, -0.0, 10, 1.0, 12345678901234567890]`: `[Infinity, -0.0, 10, 1.0, 12345678901234567890]`,
		`"\u00e9"`:                                     `"\\u00e9"`,
		` {"k": [true, false, null]} `:                 `{"k": [true, false, null]}`,
		"{\"x\": \"\x01ctl\"}":                         `{"x": " ctl"}`,
	} {
		if got := pythonJSONRoundTrip(sanitizeWebhook(in)); got != want {
			t.Errorf("round trip %q = %q, want %q", in, got, want)
		}
	}
}

func TestPrepareRequestsURL(t *testing.T) {
	for in, want := range map[string]string{
		"http://Example.COM":           "http://example.com/",
		"https://user@HOST:8080?x=1#f": "https://user@host:8080/?x=1#f",
		"example.com/x":                "ERR:Invalid URL 'example.com/x': No scheme supplied. Perhaps you meant https://example.com/x?",
		"ftp://x/y":                    "ERR:No connection adapters were found for 'ftp://x/y'",
		"http://":                      "ERR:Invalid URL 'http://': No host supplied",
		"  http://h/p q":               "http://h/p%20q",
		"mailto:a@b":                   "ERR:No connection adapters were found for 'mailto:a@b'",
	} {
		got, message := prepareRequestsURL(requoteURI(strings.TrimLeft(in, " ")))
		if message != "" {
			got = "ERR:" + message
		}
		if got != want {
			t.Errorf("prepare %q = %q, want %q", in, got, want)
		}
	}
}

func TestScheduleFieldSpecs(t *testing.T) {
	for raw, want := range map[string]any{`"10:5"`: "10:05:00", `"07:30:15,5"`: "07:30:15.500000", `"0930"`: "09:30:00", `"23"`: "23:00:00", `"1:02:03.000"`: "01:02:03"} {
		if got, problem := timeSpec(json.RawMessage(raw)); problem != nil || got != want {
			t.Errorf("time %s = %v %v", raw, got, problem)
		}
	}
	for _, raw := range []string{`"24:00"`, `"10:60"`, `""`, `1000`, `"10:00:00+02:00"`} {
		if _, problem := timeSpec(json.RawMessage(raw)); !reflect.DeepEqual(problem, []string{invalidTime}) {
			t.Errorf("time %s accepted: %v", raw, problem)
		}
	}
	spec := intListSpec(7, 32767)
	if got, problem := spec(json.RawMessage(`[1, "2"]`)); problem != nil || !reflect.DeepEqual(got, []any{int64(1), int64(2)}) {
		t.Fatalf("list: %v %v", got, problem)
	}
	if _, problem := spec(json.RawMessage(`[-1, 40000, 3000000000, "x"]`)); !reflect.DeepEqual(problem, map[string][]string{
		"0": {"Ensure this value is greater than or equal to 0."}, "1": {"Ensure this value is less than or equal to 32767."},
		"2": {"Ensure this value is less than or equal to 32767."}, "3": {"A valid integer is required."}}) {
		t.Fatalf("child errors: %v", problem)
	}
	if _, problem := spec(json.RawMessage(`[1,2,3,4,5,6,7,8]`)); !reflect.DeepEqual(problem, []string{"List contains 8 items, it should contain no more than 7."}) {
		t.Fatalf("size: %v", problem)
	}
	if got, problem := spec(json.RawMessage(`null`)); got != nil || problem != nil {
		t.Fatalf("null: %v %v", got, problem)
	}
}

func TestScheduleView(t *testing.T) {
	row := map[string]any{"schedule_type": "monthly", "monthly_type": "weeks", "run_time_weekdays": []any{1}, "monthly_days_of_month": []any{3}, "monthly_weeks_of_month": nil}
	got := scheduleView(row)
	if !reflect.DeepEqual(got["monthly_days_of_month"], []any{}) || got["monthly_weeks_of_month"] != nil || !reflect.DeepEqual(row["monthly_days_of_month"], []any{3}) {
		t.Fatalf("view %v (source %v)", got, row)
	}
	normal := map[string]any{"run_time": "10:00:00.5"}
	normalizeScheduleTime(normal)
	if normal["run_time"] != "10:00:00.500000" {
		t.Fatal(normal)
	}
}

func TestSendTwilioSMS(t *testing.T) {
	var form http.Request
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		form = *r
		user, pass, _ := r.BasicAuth()
		if r.URL.EscapedPath() != "/2010-04-01/Accounts/AC%2F1/Messages.json" || user != "AC/1" || pass != "token" {
			t.Errorf("unexpected request %s %s %s", r.URL.EscapedPath(), user, pass)
		}
		if r.PostForm.Get("To") == "+1bad" {
			w.WriteHeader(400)
			w.Write([]byte(`{"code": 21211, "message": "The 'To' number +1bad is not a valid phone number."}`))
			return
		}
		w.WriteHeader(201)
		w.Write([]byte(`{"sid": "SM1"}`))
	}))
	defer server.Close()
	old := twilioAPIBase
	twilioAPIBase = server.URL
	defer func() { twilioAPIBase = old }()
	message, err := sendTwilioSMS(context.Background(), "AC/1", "token", "+1from", "+1to", "TacticalRMM Test SMS")
	if err != nil || message != "" || form.PostForm.Get("Body") != "TacticalRMM Test SMS" || form.PostForm.Get("From") != "+1from" {
		t.Fatalf("send: %q %v %v", message, err, form.PostForm)
	}
	message, err = sendTwilioSMS(context.Background(), "AC/1", "token", "+1from", "+1bad", "x")
	if err != nil || message != "HTTP 400 error: Unable to create record: The 'To' number +1bad is not a valid phone number." {
		t.Fatalf("error: %q %v", message, err)
	}
	server.Close()
	if _, err = sendTwilioSMS(context.Background(), "AC/1", "token", "+1from", "+1to", "x"); err == nil {
		t.Fatal("transport failure must not look like a Twilio answer")
	}
}

func TestURLActionTestRequest(t *testing.T) {
	type seen struct {
		method, body, header string
	}
	requests := make(chan seen, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		requests <- seen{r.Method, string(data), r.Header.Get("X-Test")}
		w.Write([]byte("pong"))
	}))
	defer server.Close()
	s := &Server{}
	result, _, _, _ := s.sendURLActionTest(context.Background(), nil, server.URL, "{}", "{}", "get", nil)
	if !strings.Contains(result, "not a public address") || len(requests) != 0 {
		t.Fatalf("loopback target must be refused: %q", result)
	}
	for addr, public := range map[string]bool{"8.8.8.8": true, "2606:4700::1111": true, "127.0.0.1": false, "10.1.2.3": false, "192.168.0.1": false,
		"169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "::1": false, "fe80::1": false, "fd00::1": false, "::ffff:127.0.0.1": false} {
		if urlActionPublicAddr(netip.MustParseAddr(addr)) != public {
			t.Fatalf("%s public=%v", addr, !public)
		}
	}
	allow := urlActionPublicAddr
	urlActionPublicAddr = func(netip.Addr) bool { return true }
	defer func() { urlActionPublicAddr = allow }()
	result, url, body, err := s.sendURLActionTest(context.Background(), nil, server.URL+"/hook?a=b c", `{"n": 1}`, `{"X-Test": "yes"}`, "post", nil)
	if err != nil || result != "pong" || url != server.URL+"/hook?a=b%20c" || body != `{"n": 1}` {
		t.Fatalf("post: %q %q %v %v", result, url, body, err)
	}
	if got := <-requests; got != (seen{"POST", `{"n": 1}`, "yes"}) {
		t.Fatalf("server saw %+v", got)
	}
	_, url, body, err = s.sendURLActionTest(context.Background(), nil, server.URL, "{}", "{}", "get", nil)
	if err != nil || url != server.URL+"/" || body != nil {
		t.Fatalf("get: %q %v %v", url, body, err)
	}
	if got := <-requests; got.method != "GET" || got.body != "" {
		t.Fatalf("server saw %+v", got)
	}
	result, url, body, _ = s.sendURLActionTest(context.Background(), nil, server.URL, "{}", "not json", "put", nil)
	if result != "'str' object has no attribute 'items'" || url != result || body != result {
		t.Fatalf("bad headers: %q %q %v", result, url, body)
	}
	listener, _ := net.Listen("tcp", "127.0.0.1:0")
	closed := "http://" + listener.Addr().String() + "/x"
	listener.Close()
	result, url, body, _ = s.sendURLActionTest(context.Background(), nil, closed, "x", "{}", "delete", nil)
	if result == "" || url != closed || body != "None" {
		t.Fatalf("refused: %q %q %v", result, url, body)
	}
	if len(requests) != 0 {
		t.Fatal("rejected requests must not be sent")
	}
}

func TestMonitoringGate(t *testing.T) {
	t.Setenv("DEMO", "")
	s := &Server{}
	app := fiber.New()
	s.registerCoreStatus(app)
	call := func(method, path, body string, header map[string]string) (int, string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		for k, v := range header {
			req.Header.Set(k, v)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(data)
	}
	t.Setenv("MON_TOKEN", "")
	for _, tc := range []struct {
		method, path, body string
		header             map[string]string
		status             int
		text               string
	}{
		{"GET", "/core/status/", "", nil, 400, "Invalid request type\n"},
		{"POST", "/core/status/", "{", nil, 400, "Invalid json\n"},
		{"POST", "/core/status/", `{"x": 1}`, nil, 400, "Invalid payload\n"},
		{"POST", "/core/status/", `{"auth": "a"}`, nil, 401, "Missing token\n"},
		{"POST", "/core/v2/status/", "", nil, 400, "Invalid request type\n"},
		{"GET", "/core/v2/status/", "", nil, 401, "Missing X-Mon-Token header\n"},
		{"GET", "/core/v2/status/", "", map[string]string{"X-Mon-Token": "a"}, 401, "Missing mon token\n"},
	} {
		if status, text := call(tc.method, tc.path, tc.body, tc.header); status != tc.status || text != tc.text {
			t.Errorf("%s %s %s: %d %q", tc.method, tc.path, tc.body, status, text)
		}
	}
	t.Setenv("MON_TOKEN", "secret")
	if status, text := call("POST", "/core/status/", `{"auth": "wrong"}`, nil); status != 401 || text != "Not authenticated\n" {
		t.Errorf("v1 wrong token: %d %q", status, text)
	}
	if status, text := call("GET", "/core/v2/status/", "", map[string]string{"X-Mon-Token": "secre"}); status != 401 || text != "Not authenticated\n" {
		t.Errorf("v2 wrong token: %d %q", status, text)
	}
}

func TestServerScriptRouteFollowsGlobalSwitches(t *testing.T) {
	registered := func(disabled bool) bool {
		app := fiber.New()
		(&Server{ServerScriptsDisabled: disabled}).registerServerScriptTest(app)
		for _, route := range app.GetRoutes() {
			if route.Path == "/core/serverscript/test/" {
				return true
			}
		}
		return false
	}
	if !registered(false) {
		t.Fatal("route missing when server scripts are enabled")
	}
	if registered(true) {
		t.Fatal("route must not exist when server scripts are disabled globally")
	}
}

func TestCertDaysRemaining(t *testing.T) {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	write := func(notAfter time.Time) string {
		der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: now.AddDate(-1, 0, 0), NotAfter: notAfter}, &x509.Certificate{SerialNumber: big.NewInt(1)}, &key.PublicKey, key)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(t.TempDir(), "cert.pem")
		os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600)
		return path
	}
	if days, err := certDaysRemaining(write(now.Add(36*time.Hour)), now); err != nil || days != 1 {
		t.Fatalf("future: %d %v", days, err)
	}
	if days, _ := certDaysRemaining(write(now.Add(-time.Hour)), now); days != -1 {
		t.Fatalf("expired: %d", days)
	}
	if _, err := certDaysRemaining("", now); err == nil {
		t.Fatal("missing CERT_FILE accepted")
	}
}
