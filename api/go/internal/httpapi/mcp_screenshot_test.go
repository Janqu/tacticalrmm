package httpapi

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTakeScreenshotImageEncodedOnce(t *testing.T) {
	t.Setenv("QDT_MCP_ALLOWED_WRITE_TOOLS", "take_screenshot")
	raw := []byte{0xff, 0xd8, 0xff, 0xe0, 1, 2, 3}
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"image": base64.StdEncoding.EncodeToString(raw), "mime_type": "image/jpeg"})
	})
	body, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "take_screenshot", "arguments": map[string]any{"agent_id": "agent1"}}})
	req := httptest.NewRequest("POST", "http://localhost/mcp", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("X-API-KEY", "caller-key")
	out := httptest.NewRecorder()
	newMCPHandler(api, allowMCPTest).ServeHTTP(out, req)
	var response struct {
		Result struct {
			Content []map[string]any `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Body.Bytes(), &response); err != nil || len(response.Result.Content) != 1 {
		t.Fatalf("response %s", out.Body.String())
	}
	if data := response.Result.Content[0]["data"]; data != base64.StdEncoding.EncodeToString(raw) {
		t.Fatalf("image data double encoded: %v", data)
	}
}
