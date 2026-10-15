package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutesWithoutCredentialsOrWrites(t *testing.T) {
	want := "200 /api/\n401 /api/core/dashinfo/\n401 /api/v3/winupdates/\n401 /api/v3/superseded/\n401 /api/v3/1/routing-test/histresult/\n401 /api/v4/routing-test/1/chocoresult/\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" || r.ContentLength != 0 {
			t.Error("request must be read-only and unauthenticated")
		}
		w.Header().Set("Set-Cookie", "session=must-not-be-reused")
		if r.URL.Path != "/api/" {
			w.WriteHeader(401)
		}
	}))
	defer server.Close()
	var out bytes.Buffer
	if err := checkRoutes(server.URL, &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != want {
		t.Fatalf("unexpected route checks: %s", &out)
	}
}

func TestRejectIncorrectStatusesAndRedirects(t *testing.T) {
	for _, status := range []int{200, 302, 404, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/":
					w.WriteHeader(200)
				case "/api/core/dashinfo/":
					w.Header().Set("Location", "/redirect-target")
					w.WriteHeader(status)
					_, _ = w.Write([]byte("private-response-body"))
				default:
					t.Error("continued after a failed check or followed redirect")
					w.WriteHeader(401)
				}
			}))
			defer server.Close()
			var out bytes.Buffer
			err := checkRoutes(server.URL, &out)
			if err == nil || !strings.Contains(err.Error(), "expected 401") {
				t.Fatalf("incorrect status accepted: %v", err)
			}
			if strings.Contains(out.String()+err.Error(), "private-response-body") {
				t.Fatal("response body leaked")
			}
			if out.String() != "200 /api/\n" {
				t.Fatal("incorrect successful output")
			}
		})
	}
}

func TestUnreachableProxy(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	server.Close()
	var out bytes.Buffer
	if err := checkRoutes(server.URL, &out); err == nil || !strings.Contains(err.Error(), "request failed") {
		t.Fatalf("unexpected connection result: %v", err)
	}
	if out.Len() != 0 {
		t.Fatal("unreachable proxy reported success")
	}
}
