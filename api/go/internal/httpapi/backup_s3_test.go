package httpapi

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestBackupS3ObjectKey(t *testing.T) {
	cfg := BackupS3Config{Prefix: "/tenant/a/"}
	if got := cfg.objectKey("repos", "r", "blobs", "b"); got != "tenant/a/repos/r/blobs/b" {
		t.Fatal(got)
	}
}

func TestBackupRepoFromS3Key(t *testing.T) {
	if got := backupRepoFromS3Key("repos/8b5f/blobs/abc"); got != "8b5f" {
		t.Fatalf("got %q", got)
	}
	if got := backupRepoFromS3Key("other/8b5f"); got != "" {
		t.Fatalf("unexpected repo %q", got)
	}
}

func TestBackupS3AuthorizationShape(t *testing.T) {
	cfg := BackupS3Config{Endpoint: "https://s3.example.test", Region: "eu", Bucket: "bucket", AccessKey: "AK", SecretKey: "SK"}
	u, _ := url.Parse("https://s3.example.test/bucket/key")
	req := &http.Request{Method: http.MethodPut, URL: u, Header: http.Header{}}
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	auth := cfg.authorization(req, now, sha256Hex([]byte("body")))
	for _, part := range []string{"AWS4-HMAC-SHA256 Credential=AK/20260928/eu/s3/aws4_request", "SignedHeaders=host;x-amz-content-sha256;x-amz-date", "Signature="} {
		if !strings.Contains(auth, part) {
			t.Fatal(auth)
		}
	}
}

func TestBackupS3DeleteAuthorizationShape(t *testing.T) {
	cfg := BackupS3Config{Endpoint: "https://s3.example.test", Region: "eu", Bucket: "bucket", AccessKey: "AK", SecretKey: "SK"}
	u, _ := url.Parse("https://s3.example.test/bucket/health/test.txt")
	req := &http.Request{Method: http.MethodDelete, URL: u, Header: http.Header{}}
	now := time.Date(2026, 9, 28, 12, 0, 0, 0, time.UTC)
	req.Header.Set("X-Amz-Date", now.Format("20060102T150405Z"))
	auth := cfg.authorization(req, now, sha256Hex(nil))
	if !strings.Contains(auth, "AWS4-HMAC-SHA256 Credential=AK/20260928/eu/s3/aws4_request") {
		t.Fatal(auth)
	}
}

func TestBackupS3SettingsValidation(t *testing.T) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(`{"endpoint":"s3.local","secret_key":""}`), &input); err != nil {
		t.Fatal(err)
	}
	values, problems := backupS3SettingsValues(input, "existing-secret")
	if len(problems["endpoint"]) == 0 {
		t.Fatalf("bad endpoint accepted: %#v", problems)
	}
	if values["secret_key"] != "existing-secret" {
		t.Fatalf("empty secret did not keep existing secret: %#v", values)
	}

	input["endpoint"] = json.RawMessage(`"https://s3.local"`)
	_, problems = backupS3SettingsValues(input, "")
	if len(problems) > 0 {
		t.Fatalf("valid settings rejected: %#v", problems)
	}
}
