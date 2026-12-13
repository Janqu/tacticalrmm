package httpapi

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/agentbus"
	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Server) registerAgentBulk(app *fiber.App) {
	app.Add(allMethods, "/agents/actions/bulk/", s.authenticate, require("can_run_bulk"), s.bulkAgentAction)
	// AgentPerms on this literal path: GET lists, DELETE uninstalls, others edit.
	app.Add(allMethods, "/agents/maintenance/bulk/", s.authenticate, func(c fiber.Ctx) error {
		switch c.Method() {
		case fiber.MethodGet:
			return require("can_list_agents")(c)
		case fiber.MethodDelete:
			return require("can_uninstall_agents")(c)
		}
		return require("can_edit_agent")(c)
	}, s.bulkMaintenance)
}

// modelBool is BooleanField.to_python, used by QuerySet.update.
func modelBool(raw json.RawMessage) (value, truthy, ok bool) {
	switch jsonType(raw) {
	case "bool":
		_ = json.Unmarshal(raw, &value)
		return value, value, true
	case "int", "float":
		n, err := strconv.ParseFloat(string(raw), 64)
		if err == nil && (n == 0 || n == 1) {
			return n == 1, n == 1, true
		}
	case "str":
		var text string
		_ = json.Unmarshal(raw, &text)
		switch text {
		case "t", "True", "1":
			return true, true, true
		case "f", "False", "0":
			return false, true, true // non-empty strings are truthy in Python
		}
	}
	return false, false, false
}

// bulkMaintenance is agents.views.agent_maintenance: a scoped QuerySet.update
// without model signals or audit.
func (s *Server) bulkMaintenance(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPost {
		return methodNotAllowed(c)
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	var kind string
	_ = json.Unmarshal(input["type"], &kind)
	if jsonType(input["type"]) != "str" || (kind != "Client" && kind != "Site") {
		return c.Status(400).JSON("Invalid data")
	}
	id, messages := relatedID(input["id"])
	if len(messages) != 0 {
		return validationError{"id": messages}
	}
	value, truthy, ok := modelBool(input["action"])
	if !ok {
		return validationError{"action": {"Must be a valid boolean."}}
	}
	db := s.DB.WithContext(c.Context())
	if err := hasPermOnObject(db, c, kind == "Site", id); err != nil {
		return err
	}
	column := "s.client_id"
	if kind == "Site" {
		column = "a.site_id"
	}
	scoped := agentScope(db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id = a.site_id").Select("a.id").Where(column+" = ?", id), c)
	res := db.Table("agents_agent").Where("id IN (?)", scoped).Update("maintenance_mode", value)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected > 0 {
		action := "enabled"
		if !truthy {
			action = "disabled"
		}
		return c.JSON("Maintenance mode has been " + action + " on " + strconv.FormatInt(res.RowsAffected, 10) + " agents")
	}
	return c.JSON("No agents have been put in maintenance mode. You might not have permissions to the resources.")
}

func bulkStringList(raw json.RawMessage, key string, nullEmpty bool) ([]string, error) {
	out := []string{}
	if nullEmpty && jsonType(raw) == "NoneType" {
		return out, nil
	}
	var items []json.RawMessage
	if jsonType(raw) != "list" || json.Unmarshal(raw, &items) != nil {
		return nil, validationError{key: {"A list of strings is required."}}
	}
	for _, item := range items {
		var text string
		if jsonType(item) != "str" || json.Unmarshal(item, &text) != nil {
			return nil, validationError{key: {"A list of strings is required."}}
		}
		out = append(out, text)
	}
	return out, nil
}

func requiredString(input map[string]json.RawMessage, key string) (string, error) {
	var value string
	if jsonType(input[key]) != "str" || json.Unmarshal(input[key], &value) != nil {
		return "", validationError{key: {"A string is required."}}
	}
	return value, nil
}

func requiredBool(input map[string]json.RawMessage, key string) (bool, error) {
	var value bool
	if jsonType(input[key]) != "bool" || json.Unmarshal(input[key], &value) != nil {
		return false, validationError{key: {"A boolean is required."}}
	}
	return value, nil
}

// bulkTimeout accepts a positive JSON integer. Django forwards any value
// unvalidated; a non-integer would only fail later on the agent.
func bulkTimeout(input map[string]json.RawMessage) (int64, error) {
	value, err := strconv.ParseInt(string(input["timeout"]), 10, 64)
	if jsonType(input["timeout"]) != "int" || err != nil || value < 1 {
		return 0, validationError{"timeout": {"A positive integer is required."}}
	}
	return value, nil
}

type bulkAgent struct {
	ID                               int64
	AgentID, Hostname, Plat, Version string
}

// bulkAgentAction is agents.views.bulk. The Celery tasks it enqueues are run
// inline: history and audit commit first, then every message is published
// once over one NATS connection, as abulk_nats_command does. Ambiguous
// delivery is reported and never retried.
func (s *Server) bulkAgentAction(c fiber.Ctx) error {
	if c.Method() != fiber.MethodPost {
		return methodNotAllowed(c)
	}
	input, err := jsonObject(c)
	if err != nil {
		return err
	}
	target, err := requiredString(input, "target")
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	q := agentScope(db.Table("agents_agent a").Joins("JOIN clients_site s ON s.id = a.site_id"), c)
	auditTarget := ""
	var selected []string
	switch target {
	case "agents":
		if jsonType(input["agents"]) == "NoneType" || string(input["agents"]) == "[]" {
			return c.Status(400).JSON("Must select at least 1 agent")
		}
		if selected, err = bulkStringList(input["agents"], "agents", false); err != nil {
			return err
		}
		q = q.Where("a.agent_id IN ?", selected)
		auditTarget = "on multiple agents"
	case "client", "site":
		id, messages := relatedID(input[target])
		if len(messages) != 0 {
			return validationError{target: messages}
		}
		if err := hasPermOnObject(db, c, target == "site", id); err != nil {
			return err
		}
		if target == "client" {
			q = q.Where("s.client_id = ?", id)
			var name string
			if err := db.Table("clients_client").Select("name").Where("id = ?", id).Scan(&name).Error; err != nil {
				return err
			}
			auditTarget = "on all agents within client: " + name
		} else {
			q = q.Where("a.site_id = ?", id)
			var names struct{ Client, Site string }
			if err := db.Raw("SELECT cl.name AS client, s.name AS site FROM clients_site s JOIN clients_client cl ON cl.id = s.client_id WHERE s.id = ?", id).Scan(&names).Error; err != nil {
				return err
			}
			auditTarget = "on all agents within site: " + names.Client + " - " + names.Site
		}
	case "tag":
		tag, err := requiredString(input, "tag")
		if err != nil {
			return err
		}
		if tag = strings.TrimSpace(tag); tag == "" {
			return validationError{"tag": {"This field may not be blank."}}
		}
		if strings.ContainsRune(tag, 0) {
			return validationError{"tag": {"A tag may not contain NUL characters."}}
		}
		// Tags are matched like they are deduplicated: case-insensitively.
		q = q.Where("EXISTS (SELECT 1 FROM unnest(a.tags) t WHERE lower(t) = lower(?))", tag)
		auditTarget = "on all agents with tag: " + tag
	case "all":
		auditTarget = "on all agents"
	default:
		return c.Status(400).JSON("Something went wrong")
	}
	for key, filters := range map[string]map[string]string{
		"monType": {"servers": "a.monitoring_type = 'server'", "workstations": "a.monitoring_type = 'workstation'"},
		"osType":  {"windows": "a.plat = 'windows'", "linux": "a.plat = 'linux'", "darwin": "a.plat = 'darwin'"},
	} {
		raw, present := input[key]
		if !present {
			return validationError{key: {"This field is required."}}
		}
		var value string
		_ = json.Unmarshal(raw, &value)
		if filter, ok := filters[value]; ok && jsonType(raw) == "str" {
			q = q.Where(filter)
		}
	}
	var agents []bulkAgent
	if err := q.Select("a.id,a.agent_id,a.hostname,a.plat,COALESCE(a.version,'') AS version").Order("a.id").Scan(&agents).Error; err != nil {
		return err
	}
	if len(agents) == 0 {
		return c.Status(400).JSON("No agents were found meeting the selected criteria")
	}
	mode, err := requiredString(input, "mode")
	if err != nil {
		return err
	}
	// Befehle und Skripte fragen am Gerät nicht nach: Agents mit verlangter Einwilligung
	// werden übersprungen und als consent_required gemeldet, der Rest läuft.
	var consentRequired []string
	if mode == "command" || mode == "script" {
		allowed := agents[:0:0]
		for _, agent := range agents {
			if err := s.requireNoRemoteConsent(c.Context(), agent.AgentID); err != nil {
				var fe *fiber.Error
				if !errors.As(err, &fe) || fe.Code != 409 {
					return err
				}
				consentRequired = append(consentRequired, agent.Hostname)
				continue
			}
			allowed = append(allowed, agent)
		}
		if len(allowed) == 0 {
			return c.Status(409).JSON(fiber.Map{"detail": remoteConsentBlocked, "consent_required": consentRequired})
		}
		agents = allowed
	}

	// Validate the mode before any side effect.
	username := principal(c).User.Username
	shortUser := []rune(username)
	if len(shortUser) > 50 {
		shortUser = shortUser[:50]
	}
	action := mode
	var build func(tx *gorm.DB) ([]agentbus.Message, error)
	var success string
	const ht = "Check the History tab on the agent to view the results."
	count := strconv.Itoa(len(agents))
	switch mode {
	case "command":
		cmd, err := requiredString(input, "cmd")
		if err != nil {
			return err
		}
		shell, err := requiredString(input, "shell")
		if err != nil {
			return err
		}
		if shell == "custom" {
			var custom string
			if json.Unmarshal(input["custom_shell"], &custom) == nil && custom != "" {
				shell = custom
			}
		}
		timeout, err := bulkTimeout(input)
		if err != nil {
			return err
		}
		runAsUser, err := requiredBool(input, "run_as_user")
		if err != nil {
			return err
		}
		success = "Command will now be run on " + count + " agents. " + ht
		build = func(tx *gorm.DB) ([]agentbus.Message, error) {
			out := make([]agentbus.Message, 0, len(agents))
			for _, agent := range agents {
				var historyID int64
				if err := tx.Raw("INSERT INTO agents_agenthistory (agent_id,time,type,command,username,collector_all_output,save_to_agent_note) VALUES (?, ?, 'cmd_run', ?, ?, false, false) RETURNING id", agent.ID, time.Now().UTC(), cmd, string(shortUser)).Scan(&historyID).Error; err != nil {
					return nil, err
				}
				out = append(out, agentbus.Message{Subject: agent.AgentID, Payload: map[string]any{"func": "rawcmd", "timeout": timeout, "payload": map[string]any{"command": cmd, "shell": shell}, "run_as_user": runAsUser, "id": historyID}})
			}
			return out, nil
		}
	case "script":
		scriptID, messages := relatedID(input["script"])
		if len(messages) != 0 {
			return validationError{"script": messages}
		}
		var script struct {
			ID                      int64
			Name, Shell, ScriptBody string
			RunAsUser               bool
		}
		if err := db.Table("scripts_script").Select("id,name,shell,COALESCE(script_body,'') AS script_body,run_as_user").Where("id = ?", scriptID).Take(&script).Error; err != nil {
			return lookupError(err, "Script")
		}
		action = "script: " + script.Name
		args, err := bulkStringList(input["args"], "args", true)
		if err != nil {
			return err
		}
		env, err := bulkStringList(input["env_vars"], "env_vars", true)
		if err != nil {
			return err
		}
		timeout, err := bulkTimeout(input)
		if err != nil {
			return err
		}
		runAsUser, err := requiredBool(input, "run_as_user")
		if err != nil {
			return err
		}
		// Django falls back to no collector/note unless all three keys exist.
		var fieldID *int64
		var allOutput, note bool
		_, hasField := input["custom_field"]
		_, hasAll := input["collector_all_output"]
		_, hasNote := input["save_to_agent_note"]
		if hasField && hasAll && hasNote {
			if jsonType(input["custom_field"]) != "NoneType" {
				id, messages := relatedID(input["custom_field"])
				if len(messages) != 0 {
					return validationError{"custom_field": messages}
				}
				fieldID = &id
			}
			if allOutput, err = requiredBool(input, "collector_all_output"); err != nil {
				return err
			}
			if note, err = requiredBool(input, "save_to_agent_note"); err != nil {
				return err
			}
		}
		success = script.Name + " will now be run on " + count + " agents. " + ht
		build = func(tx *gorm.DB) ([]agentbus.Message, error) {
			if note {
				if err := requireScriptNoteCompletion(tx); err != nil {
					return nil, err
				}
			}
			if fieldID != nil {
				if _, err := loadScriptCollector(tx, agents[0].ID, *fieldID, false); err != nil {
					return nil, err
				}
			}
			code, err := expandScriptSnippets(script.ScriptBody, func(name string) (string, bool, error) {
				var snippet struct{ Code string }
				err := tx.Table("scripts_scriptsnippet").Select("code").Where("name = ?", name).Take(&snippet).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return "", false, nil
				}
				return snippet.Code, err == nil, err
			})
			if err != nil {
				return nil, scriptExpansionFailure(err)
			}
			var emptyLookups []string
			out := make([]agentbus.Message, 0, len(agents))
			for _, agent := range agents {
				lookup := newScriptValueResolver(tx, "agent", agent.ID)
				resolve := func(expression string) (any, error) {
					value, err := lookup(expression)
					if err == nil && value == nil {
						emptyLookups = append(emptyLookups, expression)
					}
					return value, err
				}
				agentArgs, err := expandScriptArgs(args, script.Shell, resolve)
				if err != nil {
					return nil, scriptExpansionFailure(err)
				}
				agentEnv, err := expandScriptEnv(env, script.Shell, resolve)
				if err != nil {
					return nil, scriptExpansionFailure(err)
				}
				var historyID int64
				if err := tx.Raw("INSERT INTO agents_agenthistory (agent_id,time,type,command,username,script_id,custom_field_id,collector_all_output,save_to_agent_note) VALUES (?, ?, 'script_run', '', ?, ?, ?, ?, ?) RETURNING id", agent.ID, time.Now().UTC(), string(shortUser), script.ID, fieldID, allOutput, note).Scan(&historyID).Error; err != nil {
					return nil, err
				}
				if note {
					if err := tx.Exec("INSERT INTO go_script_note_completion (history_id,agent_id) VALUES (?,?)", historyID, agent.ID).Error; err != nil {
						return nil, err
					}
				}
				out = append(out, agentbus.Message{Subject: agent.AgentID, Payload: map[string]any{"func": "runscriptfull", "id": historyID, "timeout": timeout,
					"script_args": agentArgs, "payload": map[string]any{"code": code, "shell": script.Shell}, "run_as_user": runAsUser || script.RunAsUser,
					"env_vars": agentEnv, "nushell_enable_config": s.NushellEnableConfig, "deno_default_permissions": s.DenoDefaultPermissions}})
			}
			return out, logEmptyScriptLookups(tx, emptyLookups)
		}
	case "usb":
		if !principal(c).Can("can_manage_usb") {
			return fiber.NewError(403, "You do not have permission to perform this action.")
		}
		usbAction, err := requiredString(input, "usbAction")
		if err != nil {
			return err
		}
		agentAction, deviceRule, writeProtect, known := usbBulkKind(usbAction)
		if !known {
			return validationError{"usbAction": {"Must be one of: disable_all, enable_all, enforce, write_protect_on, write_protect_off, allow_device, block_device, remove_allowed_device, remove_blocked_device, allow_port, remove_allowed_port."}}
		}
		// Write protection is a Windows storage policy; the Linux agent has no
		// equivalent, so those bulk runs stay Windows only.
		platforms := "Windows and Linux"
		if writeProtect {
			platforms = "Windows"
		}
		scope := "storage"
		if raw, ok := input["scope"]; ok {
			if err := json.Unmarshal(raw, &scope); err != nil {
				return validationError{"scope": {"Must be a string."}}
			}
		}
		if scope == "" {
			scope = "storage"
		}
		if scope != "storage" && scope != "all" {
			return validationError{"scope": {"Must be one of: storage, all."}}
		}
		eligible := make([]bulkAgent, 0, len(agents))
		for _, agent := range agents {
			if agent.Plat == "windows" || (!writeProtect && agent.Plat == "linux") {
				eligible = append(eligible, agent)
			}
		}
		if len(eligible) == 0 {
			return c.Status(400).JSON("No " + platforms + " agents were found meeting the selected criteria")
		}
		instanceID := ""
		if writeProtect {
			instanceID = strconv.FormatBool(usbAction == "write_protect_on")
		}
		if deviceRule {
			value, err := requiredString(input, "usbInstanceId")
			if err != nil {
				return err
			}
			if err := validateUSBRule("usbInstanceId", value); err != nil {
				return err
			}
			instanceID = strings.TrimSpace(value)
		}
		count = strconv.Itoa(len(eligible))
		action = "usb: " + usbAction
		success = "USB " + usbAction + " will now run on " + count + " " + platforms + " agents"
		build = func(tx *gorm.DB) ([]agentbus.Message, error) {
			out := make([]agentbus.Message, 0, len(eligible))
			for _, agent := range eligible {
				out = append(out, agentbus.Message{Subject: agent.AgentID, Payload: map[string]any{
					"func": "usb_action",
					"payload": map[string]any{
						"action":      agentAction,
						"instance_id": instanceID,
						"scope":       scope,
					},
				}})
			}
			return out, nil
		}
	case "patch":
		patchMode, _ := requiredString(input, "patchMode")
		if patchMode != "install" && patchMode != "scan" {
			break // Django audits, then answers "Something went wrong".
		}
		// bulk_*_updates_task: only agents >= 1.3.0. An unparsable version
		// makes Django's task fail before sending anything.
		eligible := []bulkAgent{}
		for _, agent := range agents {
			ok, valid := versionAtLeast(agent.Version, []int64{1, 3, 0})
			if !valid {
				return c.Status(400).JSON("Invalid agent version on " + agent.Hostname)
			}
			// Deliberate: Django also sends Windows-update commands to POSIX agents.
			if ok && agent.Plat == "windows" {
				eligible = append(eligible, agent)
			}
		}
		if patchMode == "install" {
			success = "Pending updates will now be installed on " + count + " agents"
		} else {
			success = "Patch status scan will now run on " + count + " agents"
		}
		build = func(tx *gorm.DB) ([]agentbus.Message, error) {
			out := make([]agentbus.Message, 0, len(eligible))
			for _, agent := range eligible {
				if err := tx.Table("agents_agent").Select("id").Where("id = ?", agent.ID).Clauses(clause.Locking{Strength: "UPDATE"}).Take(&struct{ ID int64 }{}).Error; err != nil {
					return nil, lookupError(err, "Agent")
				}
				if err := pruneSupersededUpdates(tx, agent.ID); err != nil {
					return nil, err
				}
				if patchMode == "scan" {
					out = append(out, agentbus.Message{Subject: agent.AgentID, Payload: map[string]any{"func": "getwinupdates"}})
					continue
				}
				// suppress(Exception) around approve_updates: roll back to a savepoint.
				_ = tx.Transaction(func(sp *gorm.DB) error {
					_, err := approveAgentUpdates(sp, agent.AgentID, nil)
					return err
				})
				guids, err := approvedUpdateGUIDs(tx, agent.ID)
				if err != nil {
					return nil, err
				}
				out = append(out, agentbus.Message{Subject: agent.AgentID, Payload: map[string]any{"func": "installwinupdates", "guids": installGUIDPayload(guids)}})
			}
			return out, nil
		}
	}
	if build != nil && s.NATS == nil {
		return fiber.NewError(501, "Agent messaging is not configured.")
	}

	// AuditLog.audit_bulk_action stores request.data plus, for agent targets,
	// the hostnames of every requested agent id (unscoped, as in Django).
	affected := map[string]any{}
	for key, raw := range input {
		affected[key] = raw
	}
	if len(consentRequired) > 0 {
		affected["consent_required"] = consentRequired
	}
	if target == "agents" {
		var hostnames []string
		if err := db.Table("agents_agent").Where("agent_id IN ?", selected).Order("id").Pluck("hostname", &hostnames).Error; err != nil {
			return err
		}
		if len(hostnames) > 0 {
			affected["agent_hostnames"] = hostnames
		}
	}
	var messages []agentbus.Message
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := audit.Write(tx, audit.Entry{Username: username, Action: "bulk_action", ObjectType: "bulk", AfterValue: affected,
			Message: username + " executed bulk " + action + " " + auditTarget, DebugInfo: map[string]any{"ip": clientIP(c)}}); err != nil {
			return err
		}
		if build == nil {
			return nil
		}
		var err error
		messages, err = build(tx)
		return err
	})
	if err != nil {
		return err
	}
	if build == nil {
		return c.Status(400).JSON("Something went wrong")
	}
	if err := s.NATS.PublishMany(c.Context(), messages, 20*time.Second); err != nil {
		var failure *agentbus.PublishError
		if errors.As(err, &failure) && failure.Ambiguous {
			return c.Status(502).JSON("The bulk request may have been sent; delivery could not be confirmed.")
		}
		return c.Status(503).JSON("Unable to publish the bulk request.")
	}
	if len(consentRequired) > 0 {
		success += " Skipped, consent_required: " + strings.Join(consentRequired, ", ") + "."
	}
	return c.JSON(success)
}

// logEmptyScriptLookups mirrors the DebugLog written by parse_script_args.
func logEmptyScriptLookups(tx *gorm.DB, expressions []string) error {
	if len(expressions) == 0 {
		return nil
	}
	var settings struct{ AgentDebugLevel string }
	if err := tx.Table("core_coresettings").Select("agent_debug_level").Order("id").Take(&settings).Error; err != nil {
		return err
	}
	if settings.AgentDebugLevel != "info" && settings.AgentDebugLevel != "warning" && settings.AgentDebugLevel != "error" {
		return nil
	}
	for _, expression := range expressions {
		message := "Couldn't lookup value for: " + expression + ". Make sure it exists"
		if err := tx.Exec("INSERT INTO logs_debuglog (entry_time,agent_id,log_level,log_type,message) VALUES (?,NULL,'error','scripting',?)", time.Now().UTC(), message).Error; err != nil {
			return err
		}
	}
	return nil
}
