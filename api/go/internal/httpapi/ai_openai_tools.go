package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
)

// aiNativeChat is a provider with native tool calling (Claude or OpenAI).
type aiNativeChat interface {
	complete(ctx context.Context, messages []aiMessage, skill *aiSkillRun, run func(string, map[string]any) (map[string]any, error)) (string, []map[string]any, error)
}

// aiOpenAITools drives the OpenAI Responses API with native function tools,
// using the key and model from Global Settings (QDT_OPENAI_CHAT_MODEL overrides
// the model). Same loop and hand-back rules as Claude. /v1/chat/completions is
// not used: reasoning models (gpt-6.x) refuse tools there and accept no
// reasoning_effort "none" either.
type aiOpenAITools struct{ url, token, model string }

const aiOpenAIResponsesURL = "https://api.openai.com/v1/responses"

func newAIOpenAITools(core map[string]any) *aiOpenAITools {
	if core["ai_provider"] == "hetzner" { // never send Hetzner chats to OpenAI; use the plain Hetzner path
		return nil
	}
	token, _ := core["open_ai_token"].(string)
	if strings.TrimSpace(token) == "" {
		return nil
	}
	model, _ := core["open_ai_model"].(string)
	if env := strings.TrimSpace(os.Getenv("QDT_OPENAI_CHAT_MODEL")); env != "" {
		model = env
	}
	return &aiOpenAITools{url: aiOpenAIResponsesURL, token: token, model: model}
}

// strict:false because the chat tool schemas are not written for strict mode
// (the Responses API defaults to strict).
var aiOpenAIToolDefs = func() []map[string]any {
	defs := make([]map[string]any, 0, len(aiChatTools))
	for _, tool := range aiChatTools {
		params := tool.InputSchema
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		defs = append(defs, map[string]any{"type": "function", "name": tool.Name, "description": tool.Description,
			"parameters": params, "strict": false})
	}
	return defs
}()

type aiOpenAIToolCall struct {
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// post sends one Responses API request and returns the response id (for the
// next round's previous_response_id), the output text and the function calls.
func (o *aiOpenAITools) post(ctx context.Context, payload map[string]any) (string, string, []aiOpenAIToolCall, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, aiChatLLMTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, o.url, bytes.NewReader(raw))
	if err != nil {
		return "", "", nil, errors.New("LLM request failed: invalid provider request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+o.token)
	resp, err := aiHTTPClient.Do(req)
	if err != nil {
		return "", "", nil, errors.New("LLM request failed: connection failed")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode >= 400 {
		var failure struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &failure)
		message := strings.ReplaceAll(failure.Error.Message, o.token, "[redacted]")
		if r := []rune(message); len(r) > 300 {
			message = string(r[:300])
		}
		return "", "", nil, fmt.Errorf("LLM API error: HTTP %d %s", resp.StatusCode, message)
	}
	var reply struct {
		ID     string `json:"id"`
		Output []struct {
			Type string `json:"type"`
			aiOpenAIToolCall
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if json.Unmarshal(body, &reply) != nil || reply.ID == "" {
		return "", "", nil, errors.New("LLM request failed: no response")
	}
	var text strings.Builder
	var calls []aiOpenAIToolCall
	for _, item := range reply.Output {
		switch item.Type {
		case "message":
			for _, part := range item.Content {
				if part.Type == "output_text" {
					text.WriteString(part.Text)
				}
			}
		case "function_call":
			calls = append(calls, item.aiOpenAIToolCall)
		}
	}
	return reply.ID, text.String(), calls, nil
}

func (o *aiOpenAITools) complete(ctx context.Context, messages []aiMessage, skill *aiSkillRun, run func(string, map[string]any) (map[string]any, error)) (string, []map[string]any, error) {
	turns := aiNativeTurns(messages)
	if len(turns) == 0 {
		return "", nil, errors.New("LLM request failed: empty conversation")
	}
	input := make([]map[string]any, 0, len(turns))
	for _, t := range turns {
		input = append(input, map[string]any{"role": t.Role, "content": t.Content})
	}
	instructions, tools := aiNativeSystemPrompt, aiOpenAIToolDefs
	if skill != nil {
		instructions += "\n\n" + skill.system
		tools = []map[string]any{}
		for _, def := range aiOpenAIToolDefs {
			if skill.allows(def["name"].(string)) {
				tools = append(tools, def)
			}
		}
	}
	payload := map[string]any{"model": o.model, "instructions": instructions, "input": input, "tools": tools}
	var inline []map[string]any
	for round := 0; ; round++ {
		id, text, calls, err := o.post(ctx, payload)
		if err != nil {
			return "", inline, err
		}
		readOnly := len(calls) > 0
		for _, call := range calls {
			readOnly = readOnly && aiChatToolIndex[call.Name].ReadOnly
		}
		if !readOnly || round >= aiClaudeMaxRounds {
			var out strings.Builder
			out.WriteString(text)
			for _, call := range calls {
				out.WriteString(aiToolTag(call.Name, call.Arguments))
			}
			return strings.TrimSpace(out.String()), inline, nil
		}
		outputs := make([]map[string]any, 0, len(calls))
		for _, call := range calls {
			args := aiDecodeArgs(call.Arguments)
			outcome, err := run(call.Name, args)
			if err != nil {
				return "", inline, err
			}
			inline = append(inline, map[string]any{"name": call.Name, "arguments": args, "outcome": outcome})
			raw, _ := json.Marshal(outcome)
			outputs = append(outputs, map[string]any{"type": "function_call_output", "call_id": call.CallID, "output": string(raw)})
		}
		// The server keeps the earlier turns, including reasoning items that
		// reasoning models need back next to their function calls.
		payload = map[string]any{"model": o.model, "instructions": instructions, "previous_response_id": id,
			"input": outputs, "tools": tools}
		if round+1 >= aiClaudeMaxRounds {
			// Last round: no more tools, the model has to answer with what it has.
			payload["tool_choice"] = "none"
		}
	}
}
