package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/amidaware/tacticalrmm/api/go/internal/accounts"
	"github.com/amidaware/tacticalrmm/api/go/internal/database"
	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
)

type nameplateRoundTrip func(*http.Request) (*http.Response, error)

func (f nameplateRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func nameplateMultipart(t *testing.T, data []byte, media string) ([]byte, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	if data != nil {
		header := textproto.MIMEHeader{"Content-Disposition": {`form-data; name="image"; filename="plate.bin"`}, "Content-Type": {media}}
		part, err := writer.CreatePart(header)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := part.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return body.Bytes(), writer.FormDataContentType()
}

func TestInventoryNameplateSafety(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}

	oversized := append([]byte(nil), pngData.Bytes()...)
	binary.BigEndian.PutUint32(oversized[16:20], 40_000_001)
	binary.BigEndian.PutUint32(oversized[20:24], 1)
	binary.BigEndian.PutUint32(oversized[29:33], crc32.ChecksumIEEE(oversized[12:29]))
	oversizedBody, oversizedMedia := nameplateMultipart(t, oversized, "image/png")
	_, _, dimensionErr := readNameplateUpload(oversizedMedia, oversizedBody)
	var dimensions nestedValidation
	if !errors.As(dimensionErr, &dimensions) || dimensions["image"] != "Image dimensions are too large (max 40 megapixels)." {
		t.Fatalf("missing dimension bound: %v", dimensionErr)
	}
	body, media := nameplateMultipart(t, pngData.Bytes(), "image/png")
	nameplateDecodeSlots <- struct{}{}
	_, _, err := readNameplateUpload(media, body)
	<-nameplateDecodeSlots
	var httpError *fiber.Error
	if !errors.As(err, &httpError) || httpError.Code != 503 {
		t.Fatalf("decoder saturation: %v", err)
	}
	big := make([]byte, inventoryAttachmentMax+1)
	body, media = nameplateMultipart(t, big, "image/png")
	if _, _, err := readNameplateUpload(media, body); err == nil {
		t.Fatal("accepted oversized image")
	}
	core := map[string]any{"open_ai_token": "secret-fixture-token", "open_ai_model": "mock"}
	for _, test := range []struct {
		label  string
		status int
		body   string
	}{
		{"redirect", 302, `{}`}, {"malformed", 200, `html`}, {"oversize", 200, strings.Repeat("x", (1<<20)+1)},
		{"transport", 0, ""}, {"trailing", 200, `{"choices":[{"message":{"content":"{} {}"}}]}`},
		{"error redact", 400, `{"error":{"message":"secret-fixture-token rejected"}}`},
	} {
		t.Run(test.label, func(t *testing.T) {
			var calls int
			client := &http.Client{Transport: nameplateRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if calls > 1 {
					t.Fatal("followed redirect")
				}
				if test.status == 0 {
					return nil, errors.New("transport includes secret-fixture-token")
				}
				return &http.Response{StatusCode: test.status, Header: http.Header{"Location": {"https://should-never-be-contacted.invalid/"}}, Body: io.NopCloser(strings.NewReader(test.body)), Request: r}, nil
			})}
			_, err := nameplateCompletion(context.Background(), client, core, pngData.Bytes(), "image/png")
			if err == nil || strings.Contains(err.Error(), "secret-fixture-token") {
				t.Fatalf("unsafe failure: %v", err)
			}
			if calls != 1 {
				t.Fatalf("provider calls=%d", calls)
			}
		})
	}
	client := &http.Client{Transport: nameplateRoundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"choices":[{"message":{"content":"{\"manufacturer\":\"\\u0073ecret-fixture-token\"}"}}]}`)), Header: http.Header{}, Request: r}, nil
	})}
	result, err := nameplateCompletion(context.Background(), client, core, nil, "image/png")
	if err != nil || result["manufacturer"] != "[redacted]" {
		t.Fatalf("success credential leak: %v %v", result, err)
	}
}

func TestInventoryNameplatePostgres(t *testing.T) {
	dsn := os.Getenv("TRMM_NAMEPLATE_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated Django harness required")
	}
	db, err := database.Open(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var schema string
	if err := db.Raw("SELECT current_schema()").Scan(&schema).Error; err != nil || !strings.HasPrefix(schema, "go_contract_") {
		t.Fatal("isolated schema required")
	}
	opts, err := redis.ParseURL(os.Getenv("TRMM_NAMEPLATE_TEST_REDIS"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(opts.Addr, "127.0.0.1:") && !strings.HasPrefix(opts.Addr, "localhost:") {
		t.Fatal("local redis required")
	}
	cache := redis.NewClient(opts)
	defer cache.Close()
	prefix := schema + ":nameplate-test:"
	key := prefix + "nameplate-extract-rate:1"
	defer cache.Del(context.Background(), key)
	s := &Server{DB: db, Cache: cache, Login: LoginConfig{ThrottlePrefix: prefix}}
	raw, err := os.ReadFile(os.Getenv("TRMM_NAMEPLATE_TEST_VECTORS"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Label                string
		Core                 map[string]any
		Data                 *string
		Media                string
		Reply, Payload, Body json.RawMessage
		Status               int
	}
	if err := json.Unmarshal(raw, &vectors); err != nil {
		t.Fatal(err)
	}
	for index, vector := range vectors {
		t.Run(fmt.Sprintf("%02d_%s", index, vector.Label), func(t *testing.T) {
			if err := db.Table("core_coresettings").Where("id=1").Updates(vector.Core).Error; err != nil {
				t.Fatal(err)
			}
			if err := cache.Del(context.Background(), key).Err(); err != nil {
				t.Fatal(err)
			}
			calls := 0
			client := &http.Client{Transport: nameplateRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				expectedURL, token := "https://api.openai.com/v1/chat/completions", vector.Core["open_ai_token"]
				if vector.Core["ai_provider"] == "minimax" {
					expectedURL, token = "https://api.minimax.io/v1/chat/completions", vector.Core["minimax_token"]
				}
				if r.URL.String() != expectedURL || r.Header.Get("Authorization") != "Bearer "+fmt.Sprint(token) {
					t.Fatal("provider URL/auth mismatch")
				}
				raw, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				var got, want any
				if json.Unmarshal(raw, &got) != nil || json.Unmarshal(vector.Payload, &want) != nil {
					t.Fatal("invalid payload")
				}
				actual, _ := json.Marshal(got)
				expected, _ := json.Marshal(want)
				if !bytes.Equal(actual, expected) {
					t.Fatal("provider payload differs from Django")
				}
				return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(vector.Reply)), Request: r}, nil
			})}
			app := fiber.New(fiber.Config{BodyLimit: 12 * 1024 * 1024, ErrorHandler: s.handleError})
			app.Post("/", func(c fiber.Ctx) error {
				c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: true}})
				return c.Next()
			}, inventoryWritePermission, func(c fiber.Ctx) error { return s.inventoryNameplateWithClient(c, client) })
			var data []byte
			if vector.Data != nil {
				data, err = base64.StdEncoding.DecodeString(*vector.Data)
				if err != nil {
					t.Fatal(err)
				}
			}
			body, media := nameplateMultipart(t, data, vector.Media)
			request := httptest.NewRequest("POST", "/", bytes.NewReader(body))
			request.Header.Set("Content-Type", media)
			response, err := app.Test(request)
			if err != nil {
				t.Fatal(err)
			}
			actual, err := io.ReadAll(response.Body)
			response.Body.Close()
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			json.Unmarshal(actual, &got)
			json.Unmarshal(vector.Body, &want)
			actual, _ = json.Marshal(got)
			expected, _ := json.Marshal(want)
			if response.StatusCode != vector.Status || !bytes.Equal(actual, expected) {
				t.Fatalf("status/body got %d %s want %d %s", response.StatusCode, actual, vector.Status, expected)
			}
			if (calls == 1) != (string(vector.Payload) != "null") {
				t.Fatalf("calls=%d", calls)
			}
		})
	}
	// Shared Redis counter admits exactly ten simultaneous requests, without resetting TTL.
	cache.Del(context.Background(), key)
	var accepted atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := nameplateRateScript.Run(context.Background(), cache, []string{key}).Int64()
			if err != nil {
				t.Error(err)
			} else if n <= 10 {
				accepted.Add(1)
			}
		}()
	}
	wg.Wait()
	ttl, err := cache.TTL(context.Background(), key).Result()
	if err != nil || accepted.Load() != 10 || ttl <= 0 || ttl > 60*time.Second {
		t.Fatalf("rate limiter admitted %d, ttl=%v err=%v", accepted.Load(), ttl, err)
	}
	s.Cache = nil
	app := fiber.New(fiber.Config{ErrorHandler: s.handleError})
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("principal", &accounts.Principal{User: accounts.User{ID: 1, IsSuperuser: true}})
		return s.inventoryNameplate(c)
	})
	response, err := app.Test(httptest.NewRequest("POST", "/", nil))
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 503 {
		t.Fatal("missing Redis must fail closed")
	}
}
