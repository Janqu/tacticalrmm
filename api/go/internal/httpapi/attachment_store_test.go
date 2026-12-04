package httpapi

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/attachcrypt"
)

// fakeS3 is an in-memory S3 with path-style and virtual-hosted addressing and ListObjectsV2.
type fakeS3 struct {
	mu       sync.Mutex
	bucket   string
	endpoint string
	objects  map[string][]byte
	modified map[string]time.Time
	headers  []http.Header
}

func newFakeS3(t *testing.T, virtual bool) (*fakeS3, *AttachmentStore) {
	t.Helper()
	f := &fakeS3{bucket: "rmm-tickets", objects: map[string][]byte{}, modified: map[string]time.Time{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	f.endpoint = srv.URL
	k := make([]byte, 32)
	rand.Read(k)
	keys, _ := attachcrypt.NewKeyring(k)
	store := &AttachmentStore{Endpoint: srv.URL, Region: "nbg1", Bucket: f.bucket, Prefix: "qdt/test", AccessKey: "AK", SecretKey: "SK", PathStyle: !virtual, Keys: keys, Client: srv.Client()}
	if virtual {
		// Route bucket.<host> to the test server.
		store.Client = &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(srv.URL, "http://"))
		}}}
	}
	return f, store
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=AK/") || r.Header.Get("X-Amz-Content-Sha256") == "" {
		w.WriteHeader(403)
		return
	}
	f.headers = append(f.headers, r.Header.Clone())
	key := strings.TrimPrefix(r.URL.Path, "/")
	if strings.HasPrefix(r.Host, f.bucket+".") {
		// virtual-hosted: bucket in host
	} else if rest, ok := strings.CutPrefix(key, f.bucket); ok {
		key = strings.TrimPrefix(rest, "/")
	} else {
		w.WriteHeader(404)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Query().Get("list-type") == "2":
		keys := []string{}
		for k := range f.objects {
			if strings.HasPrefix(k, r.URL.Query().Get("prefix")) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated>`)
		for _, k := range keys {
			fmt.Fprintf(w, `<Contents><Key>%s</Key><LastModified>%s</LastModified></Contents>`, k, f.modified[k].UTC().Format(time.RFC3339))
		}
		fmt.Fprint(w, `</ListBucketResult>`)
	case r.Method == "PUT":
		body, _ := io.ReadAll(r.Body)
		f.objects[key], f.modified[key] = body, time.Now()
	case r.Method == "GET":
		body, ok := f.objects[key]
		if !ok {
			w.WriteHeader(404)
			return
		}
		w.Write(body)
	case r.Method == "DELETE":
		delete(f.objects, key)
		w.WriteHeader(204)
	default:
		w.WriteHeader(405)
	}
}

func (f *fakeS3) age(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k := range f.modified {
		f.modified[k] = f.modified[k].Add(-d)
	}
}

func (f *fakeS3) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.objects)
}

func (f *fakeS3) get(key string) []byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.objects[key]
}

func TestAttachmentStoreRoundTrip(t *testing.T) {
	for _, virtual := range []bool{false, true} {
		f, store := newFakeS3(t, virtual)
		store.SSE = "AES256"
		ctx := context.Background()
		key, _ := store.newObjectKey()
		if !strings.HasPrefix(key, "qdt/test/attachments/") || !store.ownsKey(key) || store.ownsKey("qdt/test/attachments/x") {
			t.Fatalf("object key layout: %s", key)
		}
		plain := bytes.Repeat([]byte("Kundendatei "), 20000)
		keyID, wrapped, err := store.Put(ctx, key, 7, plain)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(f.get(key), []byte("Kundendatei")) {
			t.Fatal("plaintext reached S3")
		}
		put := f.headers[len(f.headers)-1]
		if put.Get("X-Amz-Server-Side-Encryption") != "AES256" || !strings.Contains(put.Get("Authorization"), "x-amz-server-side-encryption") {
			t.Fatalf("SSE header missing or unsigned: %v", put)
		}
		got, err := store.Get(ctx, key, 7, keyID, wrapped, attachmentMaxBytes)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("virtual=%v: round trip %v", virtual, err)
		}
		if _, err := store.Get(ctx, key, 8, keyID, wrapped, attachmentMaxBytes); err == nil {
			t.Fatal("object opened under another row id")
		}
		if _, err := store.Get(ctx, key, 7, keyID, wrapped, 10); err == nil {
			t.Fatal("size bound ignored")
		}
		objects, next, err := store.List(ctx, "")
		if err != nil || next != "" || len(objects) != 1 || objects[0].Key != key || objects[0].LastModified.IsZero() {
			t.Fatalf("list: %+v %v", objects, err)
		}
		if store.Delete(ctx, key) != nil || store.Delete(ctx, key) != nil || f.count() != 0 {
			t.Fatal("delete")
		}
	}
}

func TestLoadAttachmentStore(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	env := func(m map[string]string) func(string) string { return func(n string) string { return m[n] } }
	if s, err := LoadAttachmentStore(env(nil)); s != nil || err != nil {
		t.Fatal("unset must keep PostgreSQL storage")
	}
	if s, err := LoadAttachmentStore(env(map[string]string{"QDT_ATTACHMENT_KEY": key})); s != nil || err != nil {
		t.Fatal("key alone must keep PostgreSQL storage")
	}
	full := map[string]string{"QDT_ATTACHMENT_S3_ENDPOINT": "https://nbg1.your-objectstorage.com", "QDT_ATTACHMENT_S3_REGION": "nbg1", "QDT_ATTACHMENT_S3_BUCKET": "rmm-tickets",
		"QDT_ATTACHMENT_S3_ACCESS_KEY": "AK", "QDT_ATTACHMENT_S3_SECRET_KEY": "very-secret", "QDT_ATTACHMENT_S3_PATH_STYLE": "false", "QDT_ATTACHMENT_KEY": key}
	s, err := LoadAttachmentStore(env(full))
	if err != nil || s.PathStyle || s.Keys == nil || s.objectDir() != "attachments/" {
		t.Fatalf("hetzner config: %+v %v", s, err)
	}
	for name, value := range map[string]string{"QDT_ATTACHMENT_KEY": "", "QDT_ATTACHMENT_S3_PREFIX": "a b", "QDT_ATTACHMENT_S3_ENDPOINT": "ftp://x", "QDT_ATTACHMENT_S3_SSE": "x", "QDT_ATTACHMENT_S3_PATH_STYLE": "maybe", "QDT_ATTACHMENT_S3_BUCKET": ""} {
		bad := map[string]string{}
		for k, v := range full {
			bad[k] = v
		}
		bad[name] = value
		if _, err := LoadAttachmentStore(env(bad)); err == nil || strings.Contains(err.Error(), "very-secret") || strings.Contains(err.Error(), key) {
			t.Fatalf("%s=%q: %v", name, value, err)
		}
	}
}
