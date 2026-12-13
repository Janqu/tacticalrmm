package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// registerScriptTestDownload ports scripts.views.TestScript and download.
func (s *Server) registerScriptTestDownload(app *fiber.App) {
	app.Add(actionMethods, "/scripts/:agent_id/test/", s.authenticate, require("can_run_scripts"), s.testScript)
	app.Add(actionMethods, "/scripts/:pk<regex(^[0-9]+$)>/download/", s.authenticate, func(c fiber.Ctx) error {
		// ScriptsPerms: only GET is a read; every other method needs can_manage_scripts.
		if c.Method() == fiber.MethodGet {
			return require("can_list_scripts")(c)
		}
		return require("can_manage_scripts")(c)
	}, s.downloadScript)
}

func dbSnippetResolver(tx *gorm.DB) ScriptSnippetResolver {
	return func(name string) (string, bool, error) {
		var snippet struct{ Code string }
		err := tx.Table("scripts_scriptsnippet").Select("code").Where("name = ?", name).Take(&snippet).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return "", false, nil
		}
		return snippet.Code, err == nil, err
	}
}

func (s *Server) downloadScript(c fiber.Ctx) error {
	// @api_view(["GET"]) answers 405, including to HEAD.
	if c.Method() != fiber.MethodGet {
		return actionMethodNotAllowed(c)
	}
	pk, err := identifier(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	var script struct{ Name, Shell, ScriptBody string }
	if err := db.Table("scripts_script").Select("name, shell, COALESCE(script_body, '') AS script_body").Where("id = ?", pk).Take(&script).Error; err != nil {
		return lookupError(err, "Script")
	}
	code := script.ScriptBody
	if with, _ := lastQuery(c, "with_snippets"); with != "false" {
		if code, err = expandScriptSnippets(code, dbSnippetResolver(db)); err != nil {
			return scriptExpansionFailure(err)
		}
	}
	ext := map[string]string{"powershell": ".ps1", "cmd": ".bat", "python": ".py", "shell": ".sh", "nushell": ".nu", "deno": ".ts"}[script.Shell]
	return c.JSON(fiber.Map{"filename": script.Name + ext, "code": code})
}

type testScriptInput struct {
	Code, Shell string
	Args, Env   []string
	RunAsUser   bool
	Timeout     int64
}

// Django reads these keys unvalidated (KeyError/TypeError become 500 or a
// malformed agent payload). Go rejects them with 400 before contacting the agent.
func parseTestScript(input map[string]json.RawMessage) (testScriptInput, error) {
	var out testScriptInput
	for key, target := range map[string]*string{"code": &out.Code, "shell": &out.Shell} {
		if jsonType(input[key]) != "str" || json.Unmarshal(input[key], target) != nil {
			return out, validationError{key: {"A string is required."}}
		}
	}
	for key, target := range map[string]*[]string{"args": &out.Args, "env_vars": &out.Env} {
		*target = []string{}
		raw, present := input[key]
		if !present {
			return out, validationError{key: {"This field is required."}}
		}
		if jsonType(raw) == "NoneType" {
			continue
		}
		var entries []json.RawMessage
		if jsonType(raw) != "list" || json.Unmarshal(raw, &entries) != nil {
			return out, validationError{key: {"A list of strings is required."}}
		}
		for _, entry := range entries {
			var text string
			if jsonType(entry) != "str" || json.Unmarshal(entry, &text) != nil {
				return out, validationError{key: {"A list of strings is required."}}
			}
			*target = append(*target, text)
		}
	}
	if jsonType(input["run_as_user"]) != "bool" || json.Unmarshal(input["run_as_user"], &out.RunAsUser) != nil {
		return out, validationError{"run_as_user": {"A boolean is required."}}
	}
	var err error
	out.Timeout, err = actionTimeout(input["timeout"], 180)
	return out, err
}

// actionTimeout accepts a JSON integer or numeric string within 1..max (max 0 = unbounded).
func actionTimeout(raw json.RawMessage, max int64) (int64, error) {
	text := string(raw)
	if jsonType(raw) == "str" {
		if err := json.Unmarshal(raw, &text); err != nil {
			return 0, err
		}
	} else if jsonType(raw) != "int" {
		return 0, validationError{"timeout": {"A positive integer timeout is required."}}
	}
	number, valid := registryPage(text)
	var timeout int64
	var err error
	if valid {
		timeout, err = strconv.ParseInt(number.String(), 10, 64)
	}
	if !valid || err != nil || timeout < 1 || (max > 0 && timeout > max) {
		if max > 0 {
			return 0, validationError{"timeout": {"An integer from 1 to " + strconv.FormatInt(max, 10) + " is required."}}
		}
		return 0, validationError{"timeout": {"A positive integer timeout is required."}}
	}
	return timeout, nil
}

func (s *Server) testScript(c fiber.Ctx) error {
	id, err := agentID(c)
	if err != nil {
		return err
	}
	if err := s.hasPermOnAgent(c, id); err != nil {
		return err
	}
	if c.Method() != fiber.MethodPost {
		return actionMethodNotAllowed(c)
	}
	pk, err := s.agentPK(c, id)
	if err != nil {
		return err
	}
	// Befehle und Skripte fragen am Gerät nicht nach: gesperrt, solange eine Einwilligung verlangt ist.
	if err := s.requireNoRemoteConsent(c.Context(), id); err != nil {
		return err
	}
	if s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	request, err := parseTestScript(input)
	if err != nil {
		return err
	}
	var payload map[string]any
	var hostname string
	err = s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		lookup := newScriptValueResolver(tx, "agent", pk)
		var emptyLookups []string
		resolve := func(expression string) (any, error) {
			value, err := lookup(expression)
			if err == nil && value == nil {
				emptyLookups = append(emptyLookups, expression)
			}
			return value, err
		}
		args, err := expandScriptArgs(request.Args, request.Shell, resolve)
		if err != nil {
			return scriptExpansionFailure(err)
		}
		env, err := expandScriptEnv(request.Env, request.Shell, resolve)
		if err != nil {
			return scriptExpansionFailure(err)
		}
		code, err := expandScriptSnippets(request.Code, dbSnippetResolver(tx))
		if err != nil {
			return scriptExpansionFailure(err)
		}
		if len(emptyLookups) > 0 {
			var settings struct{ AgentDebugLevel string }
			if err := tx.Table("core_coresettings").Select("agent_debug_level").Order("id").Take(&settings).Error; err != nil {
				return err
			}
			if settings.AgentDebugLevel == "info" || settings.AgentDebugLevel == "warning" || settings.AgentDebugLevel == "error" {
				for _, expression := range emptyLookups {
					if err := tx.Exec("INSERT INTO logs_debuglog (entry_time,agent_id,log_level,log_type,message) VALUES (?,NULL,'error','scripting',?)",
						time.Now().UTC(), "Couldn't lookup value for: "+expression+". Make sure it exists").Error; err != nil {
						return err
					}
				}
			}
		}
		if err := tx.Table("agents_agent").Select("hostname").Where("id = ?", pk).Scan(&hostname).Error; err != nil {
			return err
		}
		payload = map[string]any{"func": "runscriptfull", "timeout": request.Timeout, "script_args": args,
			"payload": map[string]any{"code": code, "shell": request.Shell}, "run_as_user": request.RunAsUser, "env_vars": env,
			"nushell_enable_config": s.NushellEnableConfig, "deno_default_permissions": s.DenoDefaultPermissions}
		return nil
	})
	if err != nil {
		return err
	}
	// The global 30 second request deadline is shorter than allowed script
	// timeouts; bound this exact request by its own timeout instead.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Context()), time.Duration(request.Timeout+5)*time.Second)
	defer cancel()
	// Never resent: a lost reply cannot prove the script did not run.
	reply, requestErr := s.NATS.Request(ctx, id, payload, time.Duration(request.Timeout)*time.Second)
	status, body, err := serviceReadResponse(reply, requestErr, false)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return fiber.NewError(502, "Invalid agent reply.")
	}
	after := reply
	switch {
	case errors.Is(requestErr, agentbus.ErrTimeout):
		after = "timeout"
	case errors.Is(requestErr, agentbus.ErrUnavailable):
		after = "natsdown"
	}
	// Django audits every outcome after the agent request. A failure here cannot
	// undo execution and is reported without resending.
	username := principal(c).User.Username
	if err := audit.Write(s.DB.WithContext(ctx), audit.Entry{Username: username, Agent: &hostname, AgentID: &id,
		Action: "execute_script", ObjectType: "agent", BeforeValue: payload, AfterValue: after,
		Message: username + " tested a script on " + hostname, DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
		return err
	}
	return c.Status(status).Type("json").Send(encoded)
}
