package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	_ "golang.org/x/image/webp"
)

const nameplatePrompt = "You are reading a device nameplate/rating label photo for IT asset inventory. This may be any kind of equipment, including passive/non-networked items like monitors, projectors, server racks, cables, power supplies, or UPS units, not just computers. Extract every identifying detail you can read. Respond with ONLY a single JSON object (no markdown fences, no prose) with exactly these keys: manufacturer, model_name, serial_number, mac_address, manufacture_date, other_info, category_guess. Use a string value for anything you can read, or null if that field isn't present or legible on the label. other_info is a short free-text string for any other notable printed detail (part number, voltage, certification marks, etc.) that doesn't fit the other fields, or null if nothing else is relevant. category_guess must be exactly one of: computer, server, printer, network, ups, nas, display, phone, projector, rack, cable, power_supply, other -- pick the single best match for what kind of device this label is on, or \"other\" if genuinely unclear."

// ponytail: one decoder per worker; 40MP 16-bit PNG uses up to ~320MB of pixel storage.
// Increase concurrency only after provisioning and measuring that memory budget.
var nameplateDecodeSlots = make(chan struct{}, 1)

var nameplateRateScript = redis.NewScript(`local n = redis.call('INCR', KEYS[1]); if n == 1 then redis.call('EXPIRE', KEYS[1], 60) end; return n`)

func (s *Server) registerInventoryNameplate(app *fiber.App) {
	app.Post("/qdt_inventory/extract-nameplate/", s.authenticate, inventoryWritePermission, s.inventoryNameplate)
}

func readNameplateUpload(contentType string, body []byte) ([]byte, string, error) {
	invalid := func(message string) ([]byte, string, error) { return nil, "", nestedValidation{"image": message} }
	media, params, err := mime.ParseMediaType(contentType)
	if err != nil || media != "multipart/form-data" || params["boundary"] == "" {
		return invalid("No image uploaded.")
	}
	reader := multipart.NewReader(bytes.NewReader(body), params["boundary"])
	var data []byte
	var declared string
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return invalid("File is not a valid image.")
		}
		if part.FormName() != "image" || part.FileName() == "" {
			part.Close()
			continue
		}
		declared, _, err = mime.ParseMediaType(part.Header.Get("Content-Type"))
		if err != nil || !slices.Contains([]string{"image/jpeg", "image/png", "image/gif", "image/webp"}, declared) {
			part.Close()
			return invalid("Only JPEG/PNG/GIF/WEBP images are supported.")
		}
		data, err = io.ReadAll(io.LimitReader(part, inventoryAttachmentMax+1))
		part.Close()
		if err != nil {
			return invalid("File is not a valid image.")
		}
		if len(data) > inventoryAttachmentMax {
			return invalid("Image too large (max 10 MiB).")
		}
	}
	if data == nil {
		return invalid("No image uploaded.")
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || !slices.Contains([]string{"jpeg", "png", "gif", "webp"}, format) {
		return invalid("File is not a valid image.")
	}
	// Bound decoded memory before allocating pixels; encoded bytes alone do not bound images.
	if config.Width <= 0 || config.Height <= 0 || int64(config.Width)*int64(config.Height) > 40_000_000 {
		return invalid("Image dimensions are too large (max 40 megapixels).")
	}
	select {
	case nameplateDecodeSlots <- struct{}{}:
		defer func() { <-nameplateDecodeSlots }()
	default:
		return nil, "", fiber.NewError(503, "Nameplate image decoder busy. Try again shortly.")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return invalid("File is not a valid image.")
	}
	return data, declared, nil
}

func nameplateCompletion(ctx context.Context, client *http.Client, core map[string]any, data []byte, media string) (map[string]any, error) {
	endpoint, label, prefix := "https://api.openai.com/v1/chat/completions", "Open AI", "open_ai"
	if core["ai_provider"] == "minimax" {
		endpoint, label, prefix = "https://api.minimax.io/v1/chat/completions", "MiniMax", "minimax"
	} else if core["ai_provider"] == "hetzner" {
		endpoint, label, prefix = aiProviderURLs["hetzner"], "Hetzner AI", "hetzner"
	}
	token := checkResultText(core[prefix+"_token"])
	fail := func(message string) (map[string]any, error) { return nil, fiber.NewError(500, message) }
	if token == "" {
		return fail(label + " API key not configured (Global Settings > Open AI).")
	}
	payload := map[string]any{"model": core[prefix+"_model"], "temperature": 0.1, "max_tokens": 1000, "n": 1, "messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": nameplatePrompt}, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:" + media + ";base64," + base64.StdEncoding.EncodeToString(data), "detail": "high"}}}}}}
	if prefix != "hetzner" { // some OpenAI-compatible servers reject a null "stop"
		payload["stop"] = nil
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	bounded := *client
	bounded.Timeout = 60 * time.Second
	bounded.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := bounded.Do(request)
	if err != nil {
		return fail(label + " request failed.")
	}
	defer response.Body.Close()
	raw, err = io.ReadAll(io.LimitReader(response.Body, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return fail("The " + label + " API returned an unexpected response.")
	}
	var reply map[string]json.RawMessage
	if json.Unmarshal(raw, &reply) != nil || reply == nil {
		return fail(fmt.Sprintf("The %s API returned an unexpected response (HTTP %d).", label, response.StatusCode))
	}
	if value, present := reply["error"]; present {
		var problem any
		if json.Unmarshal(value, &problem) != nil {
			return fail("The " + label + " API returned an error.")
		}
		if fields, ok := problem.(map[string]any); ok {
			if msg, present := fields["message"]; present {
				problem = msg
			}
		}
		message := strings.ReplaceAll(pyStr(problem), token, "[redacted]")
		chars := []rune(message)
		if len(chars) > 1000 {
			message = string(chars[:1000])
		}
		return fail("The " + label + " API returned an error: " + message)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fail(fmt.Sprintf("The %s API returned an unexpected response (HTTP %d).", label, response.StatusCode))
	}
	var choices []struct{ Message struct{ Content string } }
	if json.Unmarshal(reply["choices"], &choices) != nil || len(choices) == 0 {
		return fail(fmt.Sprintf("The %s API returned no completion (HTTP %d).", label, response.StatusCode))
	}
	content := choices[0].Message.Content
	start, end := strings.Index(content, "{"), strings.LastIndex(content, "}")
	if start < 0 || end < start {
		return fail("The AI response did not contain JSON. Try a clearer photo.")
	}
	var extracted map[string]any
	decoder := json.NewDecoder(strings.NewReader(content[start : end+1]))
	decoder.UseNumber()
	if !json.Valid([]byte(content[start:end+1])) || decoder.Decode(&extracted) != nil || extracted == nil {
		return fail("The AI response could not be parsed as JSON. Try a clearer photo.")
	}
	result := map[string]any{}
	for _, field := range strings.Fields("manufacturer model_name serial_number mac_address manufacture_date other_info") {
		result[field] = redactNameplateValue(extracted[field], token)
	}
	category, ok := extracted["category_guess"].(string)
	result["category_guess"] = nil
	if ok && slices.Contains([]string{"computer", "server", "printer", "network", "ups", "nas", "display", "phone", "projector", "rack", "cable", "power_supply", "other"}, category) {
		result["category_guess"] = category
	}
	return result, nil
}

func (s *Server) inventoryNameplate(c fiber.Ctx) error {
	return s.inventoryNameplateWithClient(c, http.DefaultClient)
}
func (s *Server) inventoryNameplateWithClient(c fiber.Ctx, client *http.Client) error {
	attachmentHeaders(c)
	if s.Cache == nil {
		return fiber.NewError(503, "Nameplate rate limiter unavailable.")
	}
	ctx, cancel := context.WithTimeout(c.Context(), 65*time.Second)
	defer cancel()
	count, err := nameplateRateScript.Run(ctx, s.Cache, []string{fmt.Sprintf("%snameplate-extract-rate:%d", s.Login.ThrottlePrefix, principal(c).User.ID)}).Int64()
	if err != nil {
		return fiber.NewError(503, "Nameplate rate limiter unavailable.")
	}
	if count > 10 {
		return fiber.NewError(500, "Rate limit exceeded: max 10 nameplate scans per minute.")
	}
	data, media, err := readNameplateUpload(c.Get("Content-Type"), c.Body())
	if err != nil {
		return coreError(c, err)
	}
	core, err := readCore(s.DB.WithContext(ctx), false)
	if err != nil {
		return err
	}
	result, err := nameplateCompletion(ctx, client, core, data, media)
	if err != nil {
		return err
	}
	return c.JSON(result)
}

func redactNameplateValue(value any, token string) any {
	switch value := value.(type) {
	case string:
		return strings.ReplaceAll(value, token, "[redacted]")
	case []any:
		for i, item := range value {
			value[i] = redactNameplateValue(item, token)
		}
		return value
	case map[string]any:
		clean := make(map[string]any, len(value))
		for key, item := range value {
			clean[strings.ReplaceAll(key, token, "[redacted]")] = redactNameplateValue(item, token)
		}
		return clean
	default:
		return value
	}
}
