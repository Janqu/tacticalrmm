package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAIOpenAIToolsRetriesWithoutReasoning(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		bodies = append(bodies, body)
		if body["reasoning_effort"] != "none" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":{"message":"Function tools with reasoning_effort are not supported for gpt-6.3-astra in /v1/chat/completions. To use function tools, use /v1/responses or set reasoning_effort to 'none'."}}`))
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"finish_reason":"stop","message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()
	old := aiHTTPClient
	aiHTTPClient = srv.Client()
	defer func() { aiHTTPClient = old }()

	o := &aiOpenAITools{url: srv.URL, token: "k", model: "gpt-6.3-astra"}
	text, _, _, err := o.post(context.Background(), []map[string]any{{"role": "user", "content": "hi"}})
	if err != nil || text != "ok" || len(bodies) != 2 || !o.noReasoning {
		t.Fatalf("text=%q err=%v calls=%d noReasoning=%v", text, err, len(bodies), o.noReasoning)
	}
	if _, _, _, err := o.post(context.Background(), nil); err != nil || len(bodies) != 3 {
		t.Fatalf("second round should go straight to reasoning_effort none: err=%v calls=%d", err, len(bodies))
	}
	if aiNeedsNoReasoning("context_length_exceeded") {
		t.Fatal("unrelated 400 must not trigger the retry")
	}
}
