package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Provider endpoints are fixed like Django's views; tests swap them for httptest URLs.
var aiProviderURLs = map[string]string{
	"openai":  "https://api.openai.com/v1/chat/completions",
	"minimax": "https://api.minimax.io/v1/chat/completions",
}

var aiHTTPClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type aiProvider struct{ url, token, model, label string }

func aiProviderFrom(core map[string]any) aiProvider {
	text := func(key string) string { v, _ := core[key].(string); return v }
	if core["ai_provider"] == "minimax" {
		return aiProvider{aiProviderURLs["minimax"], text("minimax_token"), text("minimax_model"), "MiniMax"}
	}
	return aiProvider{aiProviderURLs["openai"], text("open_ai_token"), text("open_ai_model"), "Open AI"}
}

func (p aiProvider) missingKey() string {
	return p.label + " API Key not found. Open Global Settings > Open AI."
}

// redact keeps the provider key out of anything echoed to users or logs.
func (p aiProvider) redact(text string) string {
	if p.token == "" {
		return text
	}
	return strings.ReplaceAll(text, p.token, "[redacted]")
}

// post sends one OpenAI-compatible chat completion request. err is only a
// transport failure; its text never contains the key or request body.
func (p aiProvider) post(ctx context.Context, messages any, temperature float64, timeout time.Duration) (int, []byte, error) {
	raw, err := json.Marshal(map[string]any{"messages": messages, "model": p.model, "temperature": temperature, "max_tokens": 4000, "n": 1, "stop": nil})
	if err != nil {
		return 0, nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(raw))
	if err != nil {
		return 0, nil, fmt.Errorf("invalid provider request")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+p.token)
	resp, err := aiHTTPClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return 0, nil, fmt.Errorf("request timed out")
		}
		return 0, nil, fmt.Errorf("connection failed")
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return 0, nil, fmt.Errorf("response could not be read")
	}
	return resp.StatusCode, body, nil
}

func (s *Server) registerAIOpenAI(app *fiber.App) {
	app.All("/core/openai/generate/", s.authenticate, s.openAICodeCompletion)
}

// openAICodeCompletion ports core.views.OpenAICodeCompletion: any authenticated
// user, no ai_chat_enabled gate, returns the completion text as a JSON string.
func (s *Server) openAICodeCompletion(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPost {
		return fiber.NewError(405, "Method \""+c.Method()+"\" not allowed.")
	}
	core, err := readCore(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	p := aiProviderFrom(core)
	if p.token == "" {
		return c.Status(400).JSON(p.missingKey())
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var messages, prompt any
	json.Unmarshal(input["messages"], &messages)
	json.Unmarshal(input["prompt"], &prompt)
	if !pyTruthy(messages) {
		if !pyTruthy(prompt) {
			return c.Status(400).JSON("Not prompt field found")
		}
		messages = []any{map[string]any{"role": "user", "content": prompt}}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), 65*time.Second)
	defer cancel()
	status, body, err := p.post(ctx, messages, 0.5, 60*time.Second)
	if err != nil {
		return c.Status(400).JSON(p.label + " request failed: " + err.Error())
	}
	var reply map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&reply) != nil || reply == nil {
		return c.Status(400).JSON(fmt.Sprintf("The %s API returned an unexpected response (HTTP %d)", p.label, status))
	}
	if problem, ok := reply["error"]; ok {
		if fields, ok := problem.(map[string]any); ok {
			if message, ok := fields["message"]; ok {
				problem = message
			}
		}
		return c.Status(400).JSON(fmt.Sprintf("The %s API returned an error: %s", p.label, p.redact(pyStr(problem))))
	}
	content, ok := aiCompletionContent(reply)
	if !ok {
		return c.Status(400).JSON(fmt.Sprintf("The %s API returned no completion (HTTP %d)", p.label, status))
	}
	return c.JSON(content)
}

// aiCompletionContent reads choices[0].message.content (string or null).
func aiCompletionContent(reply map[string]any) (any, bool) {
	choices, _ := reply["choices"].([]any)
	if len(choices) == 0 {
		return nil, false
	}
	choice, _ := choices[0].(map[string]any)
	message, ok := choice["message"].(map[string]any)
	if !ok {
		return nil, false
	}
	return message["content"], true
}
