package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestHetznerProviderSelection(t *testing.T) {
	core := map[string]any{"ai_provider": "hetzner", "hetzner_token": "hz-secret", "hetzner_model": "m-h", "minimax_token": "mm", "open_ai_token": "oa"}
	p := aiProviderFrom(core)
	if p.id != "hetzner" || p.label != "Hetzner AI" || p.token != "hz-secret" || p.model != "m-h" ||
		p.url != "https://inference.hetzner.com/v1/chat/completions" {
		t.Fatalf("provider %+v", p)
	}
	if !strings.Contains(p.missingKey(), "Hetzner AI") {
		t.Fatal(p.missingKey())
	}
	if aiProviderFrom(map[string]any{"ai_provider": "openai"}).id != "openai" || aiProviderFrom(map[string]any{"ai_provider": "minimax"}).id != "minimax" {
		t.Fatal("other providers changed")
	}
	// Hetzner chats must never fall back to the OpenAI native-tools path with the OpenAI key.
	if newAIOpenAITools(core) != nil {
		t.Fatal("hetzner must not use the OpenAI native path")
	}
	if newAIOpenAITools(map[string]any{"ai_provider": "minimax", "open_ai_token": "oa"}) == nil {
		t.Fatal("minimax behaviour changed")
	}
}

func TestHetznerRequestBodyOmitsNulls(t *testing.T) {
	var raw []byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ = io.ReadAll(r.Body)
		w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer server.Close()
	for _, id := range []string{"hetzner", "minimax", "openai"} {
		p := aiProvider{id: id, url: server.URL, token: "t", model: "m"}
		if _, _, err := p.post(context.Background(), []aiMessage{{"user", "hi"}}, 0.5, time.Second); err != nil {
			t.Fatal(err)
		}
		var body map[string]any
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Fatal(err)
		}
		_, hasStop := body["stop"]
		if hasStop == (id == "hetzner") {
			t.Fatalf("%s: stop present=%v in %s", id, hasStop, raw)
		}
		for key, value := range body {
			if value == nil && id == "hetzner" {
				t.Fatalf("null field %s", key)
			}
		}
		if body["n"] != float64(1) || body["max_tokens"] != float64(4000) {
			t.Fatalf("%s: %s", id, raw)
		}
	}
}

func TestHetznerSettingsValidation(t *testing.T) {
	parsers := coreParsers(nil)
	ok, err := parseFields(map[string]json.RawMessage{"ai_provider": json.RawMessage(`"hetzner"`), "hetzner_token": json.RawMessage(`"k"`), "hetzner_model": json.RawMessage(`"m"`)}, parsers)
	if err != nil || ok["ai_provider"] != "hetzner" || ok["hetzner_token"] != "k" || ok["hetzner_model"] != "m" {
		t.Fatalf("%v %v", ok, err)
	}
	if _, err := parseFields(map[string]json.RawMessage{"ai_provider": json.RawMessage(`"nope"`)}, parsers); err == nil {
		t.Fatal("unknown provider accepted")
	}
	for _, field := range []string{"hetzner_token"} {
		in := false
		for _, list := range [][]string{maskedTokenFields, coreSecretFields} {
			in = false
			for _, f := range list {
				in = in || f == field
			}
			if !in {
				t.Fatalf("%s missing from masked/secret list", field)
			}
		}
	}
	if got := maskToken("hz-secret-1234"); strings.Contains(got.(string), "secret") || !strings.HasSuffix(got.(string), "1234") {
		t.Fatalf("mask %v", got)
	}
}

func TestHetznerRedaction(t *testing.T) {
	p := aiProvider{id: "hetzner", token: "hz-secret"}
	if got := p.redact("bad key hz-secret!"); strings.Contains(got, "hz-secret") {
		t.Fatal(got)
	}
	p.url = "http://127.0.0.1:1"
	if _, err := hetznerModels(context.Background(), p); err == nil || strings.Contains(err.Error(), "hz-secret") {
		t.Fatalf("error leaks key: %v", err)
	}
}

func TestHetznerModels(t *testing.T) {
	var path, auth string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, auth = r.URL.Path, r.Header.Get("Authorization")
		if auth != "Bearer hz-secret" {
			w.WriteHeader(401)
			w.Write([]byte(`{"error":"unauthorized hz-secret"}`))
			return
		}
		w.Write([]byte(`{"object":"list","data":[{"id":"b-model"},{"id":""},{"id":"a-model"}]}`))
	}))
	defer server.Close()
	p := aiProvider{id: "hetzner", url: server.URL + "/v1/chat/completions", token: "hz-secret"}
	models, err := hetznerModels(context.Background(), p)
	if err != nil || path != "/v1/models" || strings.Join(models, ",") != "a-model,b-model" {
		t.Fatalf("%v %v %s", models, err, path)
	}
	p.token = "wrong"
	if _, err := hetznerModels(context.Background(), p); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("expected key rejected, got %v", err)
	}
}

// Migration 105 must be additive and idempotent (needs the local test container, see healthReportTestDB).
func TestHetznerMigrationPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	sql, err := os.ReadFile("../../migrations/105_ai_provider_hetzner.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`ALTER TABLE core_coresettings ADD COLUMN minimax_token varchar(255), ADD COLUMN minimax_model varchar(255) NOT NULL DEFAULT ''`,
		`UPDATE core_coresettings SET minimax_model='m'`,
	} {
		if err := db.Exec(statement).Error; err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := db.Exec(string(sql)).Error; err != nil {
			t.Fatal(err)
		}
	}
	row, err := readCore(db, false)
	if err != nil {
		t.Fatal(err)
	}
	if row["hetzner_token"] != nil || row["hetzner_model"] != "" || row["minimax_model"] != "m" {
		t.Fatalf("%v", row)
	}
}

func TestHetznerNameplateRequest(t *testing.T) {
	core := map[string]any{"ai_provider": "hetzner", "hetzner_token": "hz-secret", "hetzner_model": "vision-1"}
	var url, auth string
	var body map[string]any
	client := &http.Client{Transport: nameplateRoundTrip(func(r *http.Request) (*http.Response, error) {
		url, auth = r.URL.String(), r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		json.Unmarshal(raw, &body)
		return &http.Response{StatusCode: 400, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"images not supported, key hz-secret"}}`)), Header: http.Header{}}, nil
	})}
	_, err := nameplateCompletion(context.Background(), client, core, []byte("x"), "image/png")
	if url != aiProviderURLs["hetzner"] || auth != "Bearer hz-secret" || body["model"] != "vision-1" {
		t.Fatalf("%s %s %v", url, auth, body)
	}
	if _, hasStop := body["stop"]; hasStop {
		t.Fatal("stop must be omitted")
	}
	// 4xx stays on the shared user-facing error path, key redacted.
	if err == nil || !strings.Contains(err.Error(), "Hetzner AI API returned an error") || strings.Contains(err.Error(), "hz-secret") {
		t.Fatalf("%v", err)
	}
}
