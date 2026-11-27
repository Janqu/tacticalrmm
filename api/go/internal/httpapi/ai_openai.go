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

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/gofiber/fiber/v3"
)

const (
	aiDraftMaxBody           = 256 << 10
	aiDraftMaxMessages       = 64
	aiDraftRequestsPerMinute = 6
	aiDraftRequestsPerDay    = 40
)

type aiDraftMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Provider endpoints are fixed like Django's views; tests swap them for httptest URLs.
var aiProviderURLs = map[string]string{
	"openai":  "https://api.openai.com/v1/chat/completions",
	"minimax": "https://api.minimax.io/v1/chat/completions",
}

var aiHTTPClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type aiProvider struct{ id, url, token, model, label string }

func aiProviderFrom(core map[string]any) aiProvider {
	text := func(key string) string { v, _ := core[key].(string); return v }
	if core["ai_provider"] == "minimax" {
		return aiProvider{"minimax", aiProviderURLs["minimax"], text("minimax_token"), text("minimax_model"), "MiniMax"}
	}
	return aiProvider{"openai", aiProviderURLs["openai"], text("open_ai_token"), text("open_ai_model"), "Open AI"}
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
	app.All("/core/openai/generate/", s.tokenAuthentication, s.openAICodeCompletion)
}

func aiDraftAllowed(p *accounts.Principal) bool {
	return p.Token != nil && p.User.AgentID == nil && !p.User.IsInstallerUser && !p.User.BlockDashboardLogin &&
		(p.Can("can_manage_scripts") || p.Can("can_manage_checks") ||
			p.Can("can_manage_automation_policies") || p.Can("can_manage_autotasks") || p.Can("can_manage_sites"))
}

func aiDraftMessages(input map[string]json.RawMessage) ([]aiDraftMessage, error) {
	if raw, present := input["messages"]; present {
		var messages []aiDraftMessage
		if err := json.Unmarshal(raw, &messages); err != nil || len(messages) == 0 || len(messages) > aiDraftMaxMessages {
			return nil, fiber.NewError(400, "messages must be a non-empty list of at most 64 text messages")
		}
		for _, message := range messages {
			switch message.Role {
			case "system", "user", "assistant":
			default:
				return nil, fiber.NewError(400, "Invalid message role")
			}
			if strings.TrimSpace(message.Content) == "" {
				return nil, fiber.NewError(400, "A text message may not be empty")
			}
		}
		return messages, nil
	}
	var prompt string
	if err := json.Unmarshal(input["prompt"], &prompt); err != nil || strings.TrimSpace(prompt) == "" {
		return nil, fiber.NewError(400, "A text prompt is required")
	}
	return []aiDraftMessage{{Role: "user", Content: prompt}}, nil
}

func (s *Server) openAICodeCompletion(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPost {
		return fiber.NewError(405, "Method \""+c.Method()+"\" not allowed.")
	}
	p := principal(c)
	if !aiDraftAllowed(p) {
		return errForbidden()
	}
	if len(c.Body()) > aiDraftMaxBody {
		return fiber.ErrRequestEntityTooLarge
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	messages, err := aiDraftMessages(input)
	if err != nil {
		return err
	}
	core, err := readCore(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return err
	}
	provider := aiProviderFrom(core)
	if raw, present := input["provider"]; present {
		var expected string
		if err := json.Unmarshal(raw, &expected); err != nil {
			return fiber.ErrBadRequest
		}
		if expected != provider.id {
			return fiber.NewError(409, "AI provider changed. Reload the dashboard and review the request again.")
		}
	}
	if provider.token == "" {
		return c.Status(400).JSON(provider.missingKey())
	}
	if s.Cache == nil {
		return fiber.NewError(503, "AI drafting rate limiter unavailable.")
	}
	key := fmt.Sprintf("%s{ai-draft:%d}", s.Login.ThrottlePrefix, p.User.ID)
	wait, err := loginThrottleScript.Run(c.Context(), s.Cache, []string{key + ":min", key + ":day"},
		60, aiDraftRequestsPerMinute, 86400, aiDraftRequestsPerDay).Int()
	if err != nil {
		return fiber.NewError(503, "AI drafting rate limiter unavailable.")
	}
	if wait > 0 {
		c.Set("Retry-After", fmt.Sprint(wait))
		return fiber.NewError(429, "AI drafting rate limit exceeded.")
	}
	status, body, err := provider.post(c.Context(), messages, 0.5, 60*time.Second)
	if err != nil {
		return c.Status(400).JSON(provider.label + " request failed: " + err.Error())
	}
	var reply map[string]any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if decoder.Decode(&reply) != nil || reply == nil {
		return c.Status(400).JSON(fmt.Sprintf("The %s API returned an unexpected response (HTTP %d)", provider.label, status))
	}
	if problem, ok := reply["error"]; ok {
		if fields, ok := problem.(map[string]any); ok {
			if message, ok := fields["message"]; ok {
				problem = message
			}
		}
		return c.Status(400).JSON(fmt.Sprintf("The %s API returned an error: %s", provider.label, provider.redact(pyStr(problem))))
	}
	content, ok := aiCompletionContent(reply)
	if !ok {
		return c.Status(400).JSON(fmt.Sprintf("The %s API returned no completion (HTTP %d)", provider.label, status))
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
