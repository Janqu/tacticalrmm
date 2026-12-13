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
	complete(ctx context.Context, messages []aiMessage, run func(string, map[string]any) (map[string]any, error)) (string, []map[string]any, error)
}

// aiOpenAITools drives OpenAI chat completions with the native tools field,
// using the key and model from Global Settings (QDT_OPENAI_CHAT_MODEL overrides
// the model). Same loop and hand-back rules as Claude.
type aiOpenAITools struct {
	url, token, model string
	// noReasoning is set once a model refuses tools together with its default
	// reasoning effort on /chat/completions (gpt-6.x); later rounds send
	// reasoning_effort "none" right away.
	// ponytail: tools without reasoning; move to /v1/responses to keep both.
	noReasoning bool
}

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
	return &aiOpenAITools{url: aiProviderURLs["openai"], token: token, model: model}
}

var aiOpenAIToolDefs = func() []map[string]any {
	defs := make([]map[string]any, 0, len(aiChatTools))
	for _, tool := range aiChatTools {
		params := tool.InputSchema
		if params == nil {
			params = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		defs = append(defs, map[string]any{"type": "function", "function": map[string]any{
			"name": tool.Name, "description": tool.Description, "parameters": params}})
	}
	return defs
}()

type aiOpenAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func (o *aiOpenAITools) post(ctx context.Context, messages []map[string]any) (string, string, []aiOpenAIToolCall, error) {
	payload := map[string]any{"model": o.model, "messages": messages, "tools": aiOpenAIToolDefs}
	if o.noReasoning {
		payload["reasoning_effort"] = "none"
	}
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
		if resp.StatusCode == http.StatusBadRequest && !o.noReasoning && aiNeedsNoReasoning(failure.Error.Message) {
			o.noReasoning = true
			return o.post(ctx, messages)
		}
		return "", "", nil, fmt.Errorf("LLM API error: HTTP %d %s", resp.StatusCode, message)
	}
	var reply struct {
		Choices []struct {
			FinishReason string `json:"finish_reason"`
			Message      struct {
				Content   *string            `json:"content"`
				ToolCalls []aiOpenAIToolCall `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(body, &reply) != nil || len(reply.Choices) == 0 {
		return "", "", nil, errors.New("LLM request failed: no completion")
	}
	choice := reply.Choices[0]
	text := ""
	if choice.Message.Content != nil {
		text = *choice.Message.Content
	}
	return text, choice.FinishReason, choice.Message.ToolCalls, nil
}

func (o *aiOpenAITools) complete(ctx context.Context, messages []aiMessage, run func(string, map[string]any) (map[string]any, error)) (string, []map[string]any, error) {
	turns := aiNativeTurns(messages)
	if len(turns) == 0 {
		return "", nil, errors.New("LLM request failed: empty conversation")
	}
	history := []map[string]any{{"role": "system", "content": aiNativeSystemPrompt}}
	for _, t := range turns {
		history = append(history, map[string]any{"role": t.Role, "content": t.Content})
	}
	var inline []map[string]any
	for round := 0; ; round++ {
		text, finish, calls, err := o.post(ctx, history)
		if err != nil {
			return "", inline, err
		}
		readOnly := len(calls) > 0
		for _, call := range calls {
			readOnly = readOnly && aiChatToolIndex[call.Function.Name].ReadOnly
		}
		if !readOnly || finish != "tool_calls" || round >= aiClaudeMaxRounds {
			var out strings.Builder
			out.WriteString(text)
			for _, call := range calls {
				out.WriteString(aiToolTag(call.Function.Name, call.Function.Arguments))
			}
			return strings.TrimSpace(out.String()), inline, nil
		}
		history = append(history, map[string]any{"role": "assistant", "content": text, "tool_calls": calls})
		for _, call := range calls {
			args := aiDecodeArgs(call.Function.Arguments)
			outcome, err := run(call.Function.Name, args)
			if err != nil {
				return "", inline, err
			}
			inline = append(inline, map[string]any{"name": call.Function.Name, "arguments": args, "outcome": outcome})
			raw, _ := json.Marshal(outcome)
			history = append(history, map[string]any{"role": "tool", "tool_call_id": call.ID, "content": string(raw)})
		}
	}
}

// aiNeedsNoReasoning recognises OpenAI's refusal of function tools combined
// with a reasoning effort on /chat/completions.
func aiNeedsNoReasoning(message string) bool {
	return strings.Contains(message, "reasoning_effort") && strings.Contains(message, "'none'")
}
