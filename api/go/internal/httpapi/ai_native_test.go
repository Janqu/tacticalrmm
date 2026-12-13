package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
)

// Both native providers must run read-only tools themselves and hand a
// state-changing call back unexecuted, as a tag the confirmation flow parses.
func TestAINativeProvidersGateWrites(t *testing.T) {
	claudeReplies := []string{
		`{"id":"m1","type":"message","role":"assistant","model":"m","content":[{"type":"tool_use","id":"tu_1","name":"list_clients","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`,
		`{"id":"m2","type":"message","role":"assistant","model":"m","content":[{"type":"text","text":"Neustart vorbereitet."},{"type":"tool_use","id":"tu_2","name":"reboot_agent","input":{"agent_id":"abc"}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`,
	}
	openaiReplies := []string{
		`{"choices":[{"finish_reason":"tool_calls","message":{"content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"list_clients","arguments":"{}"}}]}}]}`,
		`{"choices":[{"finish_reason":"tool_calls","message":{"content":"Neustart vorbereitet.","tool_calls":[{"id":"c2","type":"function","function":{"name":"reboot_agent","arguments":"{\"agent_id\":\"abc\"}"}}]}}]}`,
	}
	fake := func(replies []string, resultMarker string) (*httptest.Server, *[]string) {
		var bodies []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			bodies = append(bodies, string(body))
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, replies[len(bodies)-1])
		}))
		return server, &bodies
	}

	t.Setenv("QDT_ANTHROPIC_API_KEY", "test-key")
	claudeServer, claudeBodies := fake(claudeReplies, "tool_result")
	defer claudeServer.Close()
	claude := newAIClaude()
	claude.client = anthropic.NewClient(option.WithAPIKey("test-key"), option.WithBaseURL(claudeServer.URL), option.WithMaxRetries(0))

	openaiServer, openaiBodies := fake(openaiReplies, `"role":"tool"`)
	defer openaiServer.Close()
	openai := &aiOpenAITools{url: openaiServer.URL, token: "test-key", model: "m"}

	for name, tc := range map[string]struct {
		provider aiNativeChat
		bodies   *[]string
		marker   string
	}{"claude": {claude, claudeBodies, "tool_result"}, "openai": {openai, openaiBodies, `"role":"tool"`}} {
		var ran []string
		run := func(tool string, args map[string]any) (map[string]any, error) {
			ran = append(ran, tool)
			return map[string]any{"ok": true, "result": []any{"BIV"}}, nil
		}
		text, inline, err := tc.provider.complete(context.Background(),
			[]aiMessage{{"user", "Starte abc neu"}, {"assistant", "<think>x</think>"}, {"user", "bitte"}}, run)
		if err != nil {
			t.Fatal(name, err)
		}
		if len(ran) != 1 || ran[0] != "list_clients" || len(inline) != 1 {
			t.Fatalf("%s: only the read-only tool may run, ran %v", name, ran)
		}
		calls := aiExtractToolCalls(text)
		if len(calls) != 1 || calls[0].Name != "reboot_agent" || calls[0].Arguments["agent_id"] != "abc" || !strings.Contains(text, "Neustart vorbereitet.") {
			t.Fatalf("%s: write not handed back for confirmation: %q", name, text)
		}
		if len(*tc.bodies) != 2 || !strings.Contains((*tc.bodies)[1], tc.marker) || strings.Contains((*tc.bodies)[0], "<think>") {
			t.Fatalf("%s: unexpected provider requests %v", name, *tc.bodies)
		}
	}

	var sent map[string]any
	_ = json.Unmarshal([]byte((*openaiBodies)[0]), &sent)
	if tools, _ := sent["tools"].([]any); len(tools) != len(aiChatTools) {
		t.Fatal("OpenAI request must carry every chat tool")
	}
	if turns := aiNativeTurns([]aiMessage{{"user", "a"}, {"assistant", "b <tool_call>{\"name\":\"x\"}</tool_call>"}}); len(turns) != 3 || turns[2].Role != "user" || strings.Contains(turns[1].Content, "<tool_call>") {
		t.Fatalf("confirmation transcript must end with a user turn and no tags: %v", turns)
	}
}
