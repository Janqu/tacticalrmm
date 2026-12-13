package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestBackupProtectionReadOnly(t *testing.T) {
	for _, tt := range []struct {
		name        string
		code        int
		body, state string
	}{
		{"compliance", 200, `<ObjectLockConfiguration><ObjectLockEnabled>Enabled</ObjectLockEnabled><Rule><DefaultRetention><Mode>COMPLIANCE</Mode><Days>30</Days></DefaultRetention></Rule></ObjectLockConfiguration>`, "configured"},
		{"governance", 200, `<ObjectLockConfiguration><ObjectLockEnabled>Enabled</ObjectLockEnabled><Rule><DefaultRetention><Mode>GOVERNANCE</Mode><Years>1</Years></DefaultRetention></Rule></ObjectLockConfiguration>`, "configured"},
		{"no default", 200, `<ObjectLockConfiguration><ObjectLockEnabled>Enabled</ObjectLockEnabled></ObjectLockConfiguration>`, "unprotected"},
		{"disabled", 404, `<Error><Code>ObjectLockConfigurationNotFoundError</Code></Error>`, "unprotected"},
		{"missing bucket", 404, `<Error><Code>NoSuchBucket</Code></Error>`, "unknown"},
		{"denied", 403, `<Error><Code>AccessDenied</Code></Error>`, "unknown"},
		{"unsupported", 501, "unsupported", "unknown"},
		{"malformed", 200, "<html>not XML", "unknown"},
		{"oversized", 200, strings.Repeat("x", 65537), "unknown"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			requests := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				if r.Method != "GET" || r.URL.Path != "/bucket" || r.URL.RawQuery != "object-lock=" {
					t.Errorf("unsafe/wrong probe: %s %s", r.Method, r.URL)
				}
				if !strings.Contains(r.Header.Get("Authorization"), "Signature=") {
					t.Error("unsigned S3 query")
				}
				w.WriteHeader(tt.code)
				fmt.Fprint(w, tt.body)
			}))
			defer server.Close()
			cfg := BackupS3Config{Endpoint: server.URL, Region: "test", Bucket: "bucket", AccessKey: "test", SecretKey: "test", trusted: true}
			result := cfg.protection(context.Background())
			if requests != 1 || result.State != tt.state || result.CheckedAt.IsZero() {
				t.Fatalf("probe: %+v, calls %d", result, requests)
			}
		})
	}
}
