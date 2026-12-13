package httpapi

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Limits from core.views.AIChatCompletion.
const (
	aiChatMaxRequestsPerMinute = 30
	aiChatMaxToolCalls         = 10
	aiChatMaxMessageLength     = 4000
	aiChatMaxMessages          = 50
	aiChatLLMTimeout           = 120 * time.Second
	// The server WriteTimeout is 200s; tool routes keep their own deadlines.
	aiChatRequestBudget = 195 * time.Second
)

var (
	aiToolCallPattern  = regexp.MustCompile(`(?s)<tool_call>\s*(\{.*?\})\s*</tool_call>`)
	aiToolStripPattern = regexp.MustCompile(`(?s)<tool_call>.*?</tool_call>`)
	aiSecretKey        = regexp.MustCompile(`(?i)key|token|password|secret|community`)
)

var aiChatSystemPrompt = func() string {
	descriptions := make([]string, 0, len(aiChatTools))
	for _, tool := range aiChatTools {
		params, _ := json.MarshalIndent(tool.InputSchema, "  ", "  ")
		descriptions = append(descriptions, fmt.Sprintf("- %s: %s\n  parameters: %s\n  read_only: %s", tool.Name, tool.Description, params, pyStr(tool.ReadOnly)))
	}
	return "You are Tactical RMM's AI assistant. You help administrators manage their fleet.\n" +
		"You have access to the following tools. To call a tool, output one or more blocks exactly like this:\n" +
		"<tool_call>\n" +
		`{"name": "TOOL_NAME", "arguments": {"arg1": "value1"}}` + "\n" +
		"</tool_call>\n" +
		"After you receive tool results, respond to the user with a concise, helpful summary.\n" +
		"Do not ask the user for passwords, API keys, or other secrets.\n" +
		"Answer from the read tools (e.g. search_software for fleet-wide software questions). Never use " +
		"run_command or scripts to inspect the RMM server, its database or its code; if no tool covers a question, say so.\n" +
		"For read-only tools you may call them directly. For tools that change state " +
		"(run_command, run_script, reboot_agent, kill_process, control_service, run_checks), " +
		"you MUST ask the user for confirmation first and output the tool call only after they confirm.\n" +
		"Whole-disk wipes, root-level mass deletion, and ransomware precursors (deleting " +
		"shadow copies or backup catalogs, disabling recovery) are hard-blocked in run_command, " +
		"run_script_code and save_script and will fail even after confirmation - do not retry " +
		"them differently worded, tell the user it is refused.\n\n" +
		"Available tools:\n" + strings.Join(descriptions, "\n")
}()

func (s *Server) registerAIChat(app *fiber.App) {
	api := adaptor.FiberApp(app)
	app.All("/core/ai-chat/", s.authenticate, func(c fiber.Ctx) error { return s.aiChatCompletion(c, api) })
	app.All("/core/ai-chat/sessions/", s.authenticate, s.aiChatSessions)
	app.All("/core/ai-chat/sessions/:pk<regex(^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$)>/", s.authenticate, s.aiChatSessionDetail)
}

// aiChatGate is the shared prelude of every chat view: feature flag, then the
// baseline can_list_agents permission (tools still run with the caller's rights).
// A nil map means the response is decided: either err, or a written 400.
func (s *Server) aiChatGate(c fiber.Ctx, methods ...string) (map[string]any, error) {
	allowed := false
	for _, method := range methods {
		allowed = allowed || c.Method() == method || method == fiber.MethodGet && c.Method() == fiber.MethodHead
	}
	if !allowed {
		return nil, fiber.NewError(405, "Method \""+c.Method()+"\" not allowed.")
	}
	core, err := readCore(s.DB.WithContext(c.Context()), false)
	if err != nil {
		return nil, err
	}
	if core["ai_chat_enabled"] != true {
		return nil, c.Status(400).JSON("AI chat is disabled")
	}
	if p := principal(c); !p.Can("can_list_agents") || !aiChatRoleAllowed(p) {
		return nil, fiber.NewError(403, "You do not have permission to perform this action.")
	}
	return core, nil
}

// aiChatRoleAllowed binds chat to configured role ids (QDT_AI_CHAT_ROLE_IDS).
// Empty keeps the old behaviour; when set, user-level superusers need the role too.
func aiChatRoleAllowed(p *accounts.Principal) bool {
	allowed := strings.TrimSpace(os.Getenv("QDT_AI_CHAT_ROLE_IDS"))
	if allowed == "" {
		return true
	}
	if p == nil || p.User.RoleID == nil {
		return false
	}
	for _, id := range strings.Split(allowed, ",") {
		if strings.TrimSpace(id) == strconv.FormatInt(*p.User.RoleID, 10) {
			return true
		}
	}
	return false
}

func (s *Server) aiChatSessions(c fiber.Ctx) error {
	core, err := s.aiChatGate(c, fiber.MethodGet, fiber.MethodPost)
	if core == nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	user := principal(c).User.ID
	if c.Method() == fiber.MethodPost {
		input, err := jsonObject(c)
		if err != nil {
			return err
		}
		title := ""
		if raw, ok := input["title"]; ok {
			var value any
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			decoder.Decode(&value)
			// Django stores str(value) and fails with a 500 on null or >255 characters.
			if value == nil {
				return validationError{"title": {"This field may not be null."}}
			}
			title = pyStr(value)
			if len([]rune(title)) > 255 {
				return validationError{"title": {"Ensure this field has no more than 255 characters."}}
			}
		}
		id, err := aiCreateSession(db, user, title)
		if err != nil {
			return err
		}
		sessions, err := aiLoadSessions(db, "s.id = ?", id)
		if err != nil {
			return err
		}
		return c.Status(201).JSON(sessions[0])
	}
	sessions, err := aiLoadSessions(db, "s.user_id = ?", user)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"sessions": sessions})
}

func (s *Server) aiChatSessionDetail(c fiber.Ctx) error {
	core, err := s.aiChatGate(c, fiber.MethodGet, fiber.MethodDelete)
	if core == nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	sessions, err := aiLoadSessions(db, "s.id = ? AND s.user_id = ?", c.Params("pk"), principal(c).User.ID)
	if err != nil {
		return err
	}
	if len(sessions) == 0 {
		return fiber.NewError(404, "No AIChatSession matches the given query.")
	}
	if c.Method() == fiber.MethodDelete {
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("DELETE FROM core_aichatmessage WHERE session_id = ?", c.Params("pk")).Error; err != nil {
				return err
			}
			return tx.Exec("DELETE FROM core_aichatsession WHERE id = ? AND user_id = ?", c.Params("pk"), principal(c).User.ID).Error
		})
		if err != nil {
			return err
		}
		return c.JSON("ok")
	}
	return c.JSON(sessions[0])
}

func aiCreateSession(db *gorm.DB, user int64, title string) (string, error) {
	id := uuid.NewString()
	now := time.Now().UTC()
	return id, db.Exec("INSERT INTO core_aichatsession (id, user_id, title, created_at, updated_at) VALUES (?, ?, ?, ?, ?)", id, user, title, now, now).Error
}

// aiLoadSessions serializes AIChatSessionSerializer rows (newest update first)
// with their messages, in one query per table.
func aiLoadSessions(db *gorm.DB, where string, args ...any) ([]fiber.Map, error) {
	var sessions []struct {
		ID                   string
		Title                string
		CreatedAt, UpdatedAt time.Time
	}
	if err := db.Table("core_aichatsession AS s").Select("s.id::text AS id, s.title, s.created_at, s.updated_at").
		Where(where, args...).Order("s.updated_at DESC, s.id").Scan(&sessions).Error; err != nil {
		return nil, err
	}
	out := make([]fiber.Map, len(sessions))
	ids := make([]string, len(sessions))
	byID := map[string][]fiber.Map{}
	for i, session := range sessions {
		ids[i] = session.ID
		byID[session.ID] = []fiber.Map{}
	}
	if len(ids) > 0 {
		var messages []struct {
			ID        int64
			SessionID string
			Role      string
			Content   string
			ToolCalls *string
			CreatedAt time.Time
		}
		if err := db.Table("core_aichatmessage").Select("id, session_id::text AS session_id, role, content, tool_calls::text AS tool_calls, created_at").
			Where("session_id IN ?", ids).Order("created_at, id").Scan(&messages).Error; err != nil {
			return nil, err
		}
		for _, m := range messages {
			var toolCalls any
			if m.ToolCalls != nil {
				toolCalls = json.RawMessage(*m.ToolCalls)
			}
			created := m.CreatedAt
			byID[m.SessionID] = append(byID[m.SessionID], fiber.Map{"id": m.ID, "role": m.Role, "content": m.Content, "tool_calls": toolCalls, "created_at": datetime(&created)})
		}
	}
	for i, session := range sessions {
		created, updated := session.CreatedAt, session.UpdatedAt
		out[i] = fiber.Map{"id": session.ID, "title": session.Title, "created_at": datetime(&created), "updated_at": datetime(&updated), "messages": byID[session.ID]}
	}
	return out, nil
}

type aiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiToolCall struct {
	Name      string
	Arguments map[string]any
}

func aiExtractToolCalls(content string) []aiToolCall {
	var calls []aiToolCall
	for _, match := range aiToolCallPattern.FindAllStringSubmatch(content, -1) {
		var parsed map[string]any
		decoder := json.NewDecoder(strings.NewReader(match[1]))
		decoder.UseNumber()
		if decoder.Decode(&parsed) != nil {
			continue
		}
		name, ok := parsed["name"].(string)
		arguments, isMap := parsed["arguments"].(map[string]any)
		if ok && isMap {
			calls = append(calls, aiToolCall{name, arguments})
		}
	}
	return calls
}

func aiStripToolCalls(content string) string {
	return strings.TrimSpace(aiToolStripPattern.ReplaceAllString(content, ""))
}

// aiScrub is logs.models.scrub_secrets: mask string values under secret-looking keys.
func aiScrub(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			if text, ok := item.(string); ok && aiSecretKey.MatchString(key) {
				out[key] = aiMask(text)
			} else {
				out[key] = aiScrub(item)
			}
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = aiScrub(item)
		}
		return out
	case []map[string]any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = aiScrub(item)
		}
		return out
	}
	return value
}

// Tool results go to the external LLM only after the audit log's secret scrub.
func aiConfirmedToolMessage(name string, outcome map[string]any) aiMessage {
	result, _ := json.Marshal(aiScrub(outcome))
	return aiMessage{"user", fmt.Sprintf("Tool '%s' executed. Result: %s", name, result)}
}

func aiToolResultsMessage(executed []map[string]any) aiMessage {
	results, _ := json.MarshalIndent(aiScrub(executed), "", "  ")
	return aiMessage{"user", "Tool results:\n" + string(results)}
}

func aiMask(value string) string {
	r := []rune(value)
	if len(r) <= 4 {
		return strings.Repeat("•", len(r))
	}
	return strings.Repeat("•", len(r)-4) + string(r[len(r)-4:])
}

type aiChatTurn struct {
	s         *Server
	c         fiber.Ctx
	ctx       context.Context
	llm       aiProvider
	call      aiCall
	sessionID any              // the request's session_id, as Django audits it
	native    aiNativeChat     // Claude/OpenAI with native tools; nil = legacy tags
	inline    []map[string]any // read-only tools the native provider already ran
	skill     *aiSkillRun      // active KI-Skill, nil = none
}

// complete calls the LLM; the returned text is safe to show (key redacted).
func (t *aiChatTurn) complete(messages []aiMessage) (string, error) {
	if t.native != nil {
		text, inline, err := t.native.complete(t.ctx, messages, t.skill, func(name string, args map[string]any) (map[string]any, error) {
			return t.execute(name, args, false)
		})
		t.inline = append(t.inline, inline...)
		return text, err
	}
	status, body, err := t.llm.post(t.ctx, messages, 0.3, aiChatLLMTimeout)
	if err != nil {
		return "", fmt.Errorf("LLM request failed: %s", err)
	}
	if status >= 400 {
		text := []rune(string(body))
		if len(text) > 500 {
			text = text[:500]
		}
		return "", fmt.Errorf("LLM API error: %s", t.llm.redact(string(text)))
	}
	var reply map[string]any
	if json.Unmarshal(body, &reply) != nil {
		return "", fmt.Errorf("LLM request failed: invalid response (HTTP %d)", status)
	}
	content, ok := aiCompletionContent(reply)
	if !ok {
		return "", fmt.Errorf("LLM request failed: no completion (HTTP %d)", status)
	}
	text, _ := content.(string)
	return text, nil
}

// execute runs one tool as the calling user and writes the ai_chat_tool audit entry.
func (t *aiChatTurn) execute(name string, arguments any, confirmed bool) (map[string]any, error) {
	if !t.skill.allows(name) {
		return map[string]any{"ok": false, "error": "Werkzeug ist für diesen Skill nicht freigegeben: " + name}, nil
	}
	outcome := aiRunTool(name, arguments, t.call)
	username := principal(t.c).User.Username
	message := fmt.Sprintf(`%s invoked AI chat tool "%s"`, username, name)
	if confirmed {
		message += " (confirmed)"
	}
	entry := audit.Entry{Username: username, Action: "ai_chat_tool", ObjectType: "coresettings", Message: message,
		BeforeValue: map[string]any{"arguments": aiScrub(arguments), "confirmed": confirmed},
		AfterValue:  aiScrub(outcome), DebugInfo: map[string]any{}}
	if args, ok := arguments.(map[string]any); ok && pyTruthy(args["agent_id"]) {
		agentID := pyStr(args["agent_id"])
		entry.AgentID, entry.ObjectType = &agentID, "agent"
	}
	if pyTruthy(t.sessionID) {
		entry.DebugInfo["session_id"] = pyStr(t.sessionID)
	}
	return outcome, audit.Write(t.s.DB.WithContext(t.ctx), entry)
}

func (s *Server) aiChatCompletion(c fiber.Ctx, api http.Handler) error {
	core, err := s.aiChatGate(c, fiber.MethodPost)
	if core == nil {
		return err
	}
	user := principal(c).User
	if s.Cache == nil {
		return fiber.NewError(503, "AI chat rate limiter unavailable.")
	}
	// Tools and LLM calls may outlast the generic 30s request deadline.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), aiChatRequestBudget)
	defer cancel()
	count, err := nameplateRateScript.Run(ctx, s.Cache, []string{fmt.Sprintf("%sai-chat-rate-%d", s.Login.ThrottlePrefix, user.ID)}).Int64()
	if err != nil {
		return fiber.NewError(503, "AI chat rate limiter unavailable.")
	}
	if count > aiChatMaxRequestsPerMinute {
		return c.Status(400).JSON("Rate limit exceeded: max 30 AI chat requests per minute.")
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	field := func(key string) any {
		var value any
		if raw, ok := input[key]; ok {
			decoder := json.NewDecoder(bytes.NewReader(raw))
			decoder.UseNumber()
			decoder.Decode(&value)
		}
		return value
	}
	rawMessages := []any{}
	if raw, present := input["messages"]; present {
		list, ok := field("messages").([]any)
		if !ok || jsonType(raw) == "NoneType" {
			return c.Status(400).JSON("messages must be a list")
		}
		rawMessages = list
	}
	if len(rawMessages) > aiChatMaxMessages {
		return c.Status(400).JSON(fmt.Sprintf("Too many messages. Max %d allowed.", aiChatMaxMessages))
	}
	contentOf := func(msg map[string]any) string {
		content, ok := msg["content"]
		if !ok {
			return ""
		}
		return pyStr(content)
	}
	// Only user/assistant turns pass: a client "system" message would sit in
	// front of the real system prompt.
	messages := []aiMessage{}
	title := ""
	for _, item := range rawMessages {
		msg, _ := item.(map[string]any)
		if len([]rune(contentOf(msg))) > aiChatMaxMessageLength {
			return c.Status(400).JSON(fmt.Sprintf("Message too long. Max %d characters.", aiChatMaxMessageLength))
		}
		if role, _ := msg["role"].(string); role == "user" || role == "assistant" {
			messages = append(messages, aiMessage{role, contentOf(msg)})
			if role == "user" {
				title = contentOf(msg)
			}
		}
	}
	if r := []rune(title); len(r) > 100 {
		title = string(r[:100])
	}
	llm := aiProviderFrom(core)
	native, problem := aiPickNative(pyStr(field("provider")), core)
	if problem != "" {
		return c.Status(400).JSON(problem)
	}
	if llm.token == "" && native == nil {
		return c.Status(400).JSON(llm.missingKey())
	}
	turn := &aiChatTurn{s: s, c: c, ctx: ctx, llm: llm, native: native, sessionID: field("session_id"),
		call: aiInternalCall(ctx, api, c.Get("Authorization"), c.Get("X-API-KEY"))}
	db := s.DB.WithContext(ctx)
	skill, skillReply, err := aiSkillForChat(db, user.ID, messages)
	if err != nil {
		return err
	}
	turn.skill = skill
	// The skill block comes after the base rules and never replaces them.
	chat := []aiMessage{{"system", aiChatSystemPrompt}}
	if skill != nil {
		chat = append(chat, aiMessage{"system", skill.system})
	}
	chat = append(chat, messages...)
	content := skillReply
	if skillReply == "" {
		if content, err = turn.complete(chat); err != nil {
			return c.Status(400).JSON(err.Error())
		}
	}
	session, err := aiSessionFor(db, user.ID, turn.sessionID, title)
	if err != nil {
		return err
	}
	respond := func(message string, executed, pending []map[string]any) error {
		executed = append(append([]map[string]any{}, turn.inline...), executed...)
		return c.JSON(fiber.Map{"message": message, "executed_tools": executed, "pending_tool_calls": pending, "session_id": session})
	}
	calls := aiExtractToolCalls(content)
	if len(calls) == 0 || skillReply != "" {
		if err := aiSaveTurn(db, session, messages, content, nil, nil, ""); err != nil {
			return err
		}
		return respond(content, []map[string]any{}, []map[string]any{})
	}
	if len(calls) > aiChatMaxToolCalls {
		return c.Status(400).JSON(fmt.Sprintf("Too many tool calls. Max %d allowed.", aiChatMaxToolCalls))
	}
	executed, pending := []map[string]any{}, []map[string]any{}
	followUp := func(extra aiMessage) (string, error) {
		final, err := turn.complete(append(append(chat[:len(chat):len(chat)], aiMessage{"assistant", content}), extra))
		if err != nil && !strings.HasPrefix(err.Error(), "LLM request failed") {
			// Django reports every follow-up failure as a request failure.
			err = errors.New("LLM request failed: " + strings.TrimPrefix(err.Error(), "LLM API error: "))
		}
		return final, err
	}
	// A confirmed tool runs alone, and only if the assistant proposed exactly it.
	if confirmed, ok := field("confirmed_tool").(map[string]any); ok && pyTruthy(confirmed["name"]) {
		arguments, present := confirmed["arguments"]
		if !present {
			arguments = map[string]any{}
		}
		proposed, err := aiWasProposed(db, session, confirmed["name"], arguments)
		if err != nil {
			return err
		}
		if !proposed {
			return c.Status(400).JSON("this tool call was not proposed in this session")
		}
		name := pyStr(confirmed["name"])
		outcome, err := turn.execute(name, arguments, true)
		if err != nil {
			return err
		}
		executed = append(executed, map[string]any{"name": name, "arguments": arguments, "outcome": outcome})
		final, err := followUp(aiConfirmedToolMessage(name, outcome))
		if err != nil {
			return c.Status(400).JSON(err.Error())
		}
		if err := aiSaveTurn(db, session, messages, content, executed, nil, final); err != nil {
			return err
		}
		return respond(aiStripToolCalls(final), executed, []map[string]any{})
	}
	// Otherwise read-only tools run now and state-changing ones need confirmation.
	for _, call := range calls {
		// A tool outside the skill's allowlist is refused by execute, so it never waits for confirmation.
		if aiChatToolIndex[call.Name].ReadOnly || !turn.skill.allows(call.Name) {
			outcome, err := turn.execute(call.Name, call.Arguments, false)
			if err != nil {
				return err
			}
			executed = append(executed, map[string]any{"name": call.Name, "arguments": call.Arguments, "outcome": outcome})
		} else {
			pending = append(pending, map[string]any{"name": call.Name, "arguments": call.Arguments, "requires_confirmation": true,
				"description": fmt.Sprintf("This will execute the '%s' tool on the RMM.", call.Name)})
		}
	}
	if len(pending) > 0 {
		if err := aiSaveTurn(db, session, messages, content, executed, pending, ""); err != nil {
			return err
		}
		return respond(aiStripToolCalls(content), executed, pending)
	}
	final, err := followUp(aiToolResultsMessage(executed))
	if err != nil {
		return c.Status(400).JSON(err.Error())
	}
	if err := aiSaveTurn(db, session, messages, content, executed, nil, final); err != nil {
		return err
	}
	return respond(aiStripToolCalls(final), executed, []map[string]any{})
}

// aiSessionFor returns the caller's own session, or creates one. Another
// user's (or a malformed) session_id silently yields a new session, as in Django.
func aiSessionFor(db *gorm.DB, user int64, requested any, title string) (string, error) {
	if text, ok := requested.(string); ok && text != "" {
		if id, err := uuid.Parse(text); err == nil {
			var found []string
			if err := db.Table("core_aichatsession").Where("id = ? AND user_id = ?", id.String(), user).Pluck("id::text", &found).Error; err != nil {
				return "", err
			}
			if len(found) > 0 {
				return found[0], nil
			}
		}
	}
	return aiCreateSession(db, user, title)
}

// aiWasProposed: a confirmed tool must match a pending call of the session's
// latest assistant message, or "confirmed" would execute anything a client sends.
func aiWasProposed(db *gorm.DB, session string, name, arguments any) (bool, error) {
	var stored []sql.NullString
	if err := db.Table("core_aichatmessage").Where("session_id = ? AND role = 'assistant'", session).
		Order("id DESC").Limit(1).Pluck("tool_calls::text", &stored).Error; err != nil {
		return false, err
	}
	if len(stored) == 0 || !stored[0].Valid {
		return false, nil
	}
	var calls struct {
		Pending []map[string]any `json:"pending_tool_calls"`
	}
	json.Unmarshal([]byte(stored[0].String), &calls)
	// Compare as plain JSON values so 1 and 1.0 match like Python's ==.
	var want any
	raw, _ := json.Marshal(arguments)
	json.Unmarshal(raw, &want)
	wantName, _ := json.Marshal(name)
	for _, p := range calls.Pending {
		got, ok := p["arguments"]
		if !ok {
			got = map[string]any{}
		}
		gotName, _ := json.Marshal(p["name"])
		if bytes.Equal(gotName, wantName) && reflect.DeepEqual(got, want) {
			return true, nil
		}
	}
	return false, nil
}

// aiSaveTurn replaces the stored conversation with this turn (Django _save_chat_turn).
func aiSaveTurn(db *gorm.DB, session string, messages []aiMessage, assistant string, executed, pending []map[string]any, final string) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("DELETE FROM core_aichatmessage WHERE session_id = ?", session).Error; err != nil {
			return err
		}
		insert := func(role, content string, toolCalls *string) error {
			return tx.Exec("INSERT INTO core_aichatmessage (session_id, role, content, tool_calls, created_at) VALUES (?, ?, ?, ?::jsonb, ?)",
				session, role, content, toolCalls, time.Now().UTC()).Error
		}
		for _, m := range messages {
			if err := insert(m.Role, m.Content, nil); err != nil {
				return err
			}
		}
		var toolCalls *string
		if len(executed) > 0 || len(pending) > 0 {
			value := map[string]any{}
			if len(executed) > 0 {
				value["executed_tools"] = executed
			}
			if len(pending) > 0 {
				value["pending_tool_calls"] = pending
			}
			raw, err := json.Marshal(value)
			if err != nil {
				return err
			}
			text := string(raw)
			toolCalls = &text
		}
		if err := insert("assistant", assistant, toolCalls); err != nil {
			return err
		}
		if final != "" {
			return insert("assistant", final, nil)
		}
		return nil
	})
}

// aiPickNative chooses the provider for this request: "anthropic" (Claude, key
// from QDT_ANTHROPIC_API_KEY), "openai" (key from Global Settings), or empty
// for Claude, then OpenAI, then the legacy text-tag provider.
func aiPickNative(requested string, core map[string]any) (aiNativeChat, string) {
	openai := newAIOpenAITools(core)
	switch requested {
	case "anthropic":
		if aiClaudeChat == nil {
			return nil, "Claude ist auf dem Server nicht eingerichtet."
		}
		return aiClaudeChat, ""
	case "openai":
		if openai == nil {
			return nil, "OpenAI API Key fehlt. Global Settings > Open AI."
		}
		return openai, ""
	case "", "None":
		if aiClaudeChat != nil {
			return aiClaudeChat, ""
		}
		if openai != nil {
			return openai, ""
		}
		return nil, ""
	default:
		return nil, "Unbekannter KI-Anbieter."
	}
}
