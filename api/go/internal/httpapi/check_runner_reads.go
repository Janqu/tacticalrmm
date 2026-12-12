package httpapi

import (
	"encoding/json"
	"errors"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// effectiveRunnableChecks is shared by dispatch and result authorization.
func effectiveRunnableChecks(db *gorm.DB, id int64, agentID string) ([]int64, error) {
	policyContext, err := resolveAgentPolicies(db, agentID)
	if err != nil {
		return nil, err
	}
	if policyContext.ID != id {
		return nil, agentNotFound()
	}
	policyIDs := []int64{}
	for _, p := range policyContext.Policies {
		policyIDs = append(policyIDs, p.ID)
	}
	query := db.Table("checks_check ch").Joins("LEFT JOIN scripts_script sc ON sc.id=ch.script_id").Where("ch.agent_id=?", id)
	if len(policyIDs) > 0 {
		query = query.Or("ch.policy_id IN ?", policyIDs)
	}
	var all []inheritedCheck
	if err := query.Select("COALESCE(to_jsonb(ch)->'hardware_config'->>'kind','') AS hardware_kind,ch.id,ch.agent_id,ch.policy_id,ch.check_type,ch.disk,ch.ip,ch.svc_name,ch.script_id,ch.log_name,ch.event_id,to_jsonb(sc.supported_platforms) AS platforms").Order("ch.id").Find(&all).Error; err != nil {
		return nil, err
	}
	direct := []inheritedCheck{}
	byPolicy := map[int64][]inheritedCheck{}
	ids := []int64{}
	for _, ch := range all {
		if ch.Agent != nil && *ch.Agent == id {
			direct = append(direct, ch)
		}
		if ch.Policy != nil {
			byPolicy[*ch.Policy] = append(byPolicy[*ch.Policy], ch)
		}
	}
	inherited, overridden, err := selectInheritedChecks(direct, byPolicy, policyContext.Policies, policyContext.Platform)
	if err != nil {
		return nil, err
	}
	excluded := map[int64]bool{}
	for _, pk := range overridden {
		excluded[pk] = true
	}
	for _, ch := range direct {
		if !excluded[ch.ID] {
			ids = append(ids, ch.ID)
		}
	}
	ids = append(ids, inherited...)
	return ids, nil
}

func (s *Server) agentCheckRunner(c fiber.Ctx) error {
	id, err := s.statusAgent(c)
	if err != nil {
		return err
	}
	db := s.DB.WithContext(c.Context())
	ids, err := effectiveRunnableChecks(db, id, c.Params("agentid"))
	if err != nil {
		return err
	}
	var base int
	if err := db.Table("agents_agent").Select("check_interval").Where("id=?", id).Scan(&base).Error; err != nil {
		return err
	}
	force := strings.HasSuffix(c.Path(), "/runchecks/")
	interval := max(base, 15)
	if !force {
		interval, err = checkIntervalFor(db, base, ids)
		if err != nil {
			return err
		}
		interval += 1 + rand.IntN(60)
	}
	out := []map[string]any{}
	if len(ids) > 0 {
		query := db.Table("checks_check ch").Where("ch.id IN ?", ids)
		if !force {
			query = query.Where(`NOT EXISTS (SELECT 1 FROM checks_checkresult r WHERE r.agent_id=? AND r.assigned_check_id=ch.id AND r.last_run>=?::timestamptz-(CASE WHEN ch.run_interval>0 THEN ch.run_interval ELSE ? END)*interval '1 second')`, id, time.Now().UTC(), max(base, 15))
		}
		var records []struct{ Payload json.RawMessage }
		if err := query.Select("to_jsonb(ch) AS payload").Order("ch.id").Find(&records).Error; err != nil {
			return err
		}
		scripts := newRunnerScripts()
		for _, record := range records {
			row, err := runnerCheckPayloadCached(db, id, record.Payload, scripts)
			if err != nil {
				return err
			}
			out = append(out, row)
		}
	}
	return c.JSON(fiber.Map{"agent": id, "check_interval": interval, "checks": out})
}

// runnerScript is a check's script as the agent receives it.
type runnerScript struct {
	ScriptBody, Shell string
	RunAsUser         bool
	Env               json.RawMessage
	ScriptHash        *string
}

// runnerScripts memoizes scripts and snippets within one checkrunner
// response: policy checks often share scripts and snippets.
type runnerScripts struct {
	scripts  map[any]runnerScript
	snippets map[string]*string
}

func newRunnerScripts() *runnerScripts {
	return &runnerScripts{scripts: map[any]runnerScript{}, snippets: map[string]*string{}}
}

func runnerCheckPayload(db *gorm.DB, agentPK int64, raw json.RawMessage) (map[string]any, error) {
	return runnerCheckPayloadCached(db, agentPK, raw, newRunnerScripts())
}

func runnerCheckPayloadCached(db *gorm.DB, agentPK int64, raw json.RawMessage, cache *runnerScripts) (map[string]any, error) {
	row, err := decodeRow(raw)
	if err != nil {
		return nil, err
	}
	renameAlertFields(row, "agent", "policy", "script")
	for _, key := range []string{"policy", "overridden_by_policy", "name", "email_alert", "text_alert", "fails_b4_alert", "svc_display_name", "svc_policy_mode", "created_by", "created_time", "modified_by", "modified_time", "dashboard_alert"} {
		delete(row, key)
	}
	scriptID := row["script"]
	row["script"] = nil
	args, env := []string{}, []string{}
	if scriptID != nil {
		script, ok := cache.scripts[scriptID]
		if !ok {
			if err := db.Table("scripts_script").Select("COALESCE(script_body,'') AS script_body,shell,run_as_user,to_jsonb(env_vars) AS env,script_hash").Where("id=?", scriptID).Take(&script).Error; err != nil {
				return nil, err
			}
			cache.scripts[scriptID] = script
		}
		code, err := expandScriptSnippets(script.ScriptBody, func(name string) (string, bool, error) {
			if code, ok := cache.snippets[name]; ok {
				return derefString(code), code != nil, nil
			}
			var snippet struct{ Code string }
			err := db.Table("scripts_scriptsnippet").Select("code").Where("name=?", name).Take(&snippet).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				cache.snippets[name] = nil
				return "", false, nil
			}
			if err != nil {
				return "", false, err
			}
			cache.snippets[name] = &snippet.Code
			return snippet.Code, true, nil
		})
		if err != nil {
			return nil, scriptExpansionFailure(err)
		}
		var scriptEnv []string
		if len(script.Env) > 0 {
			if err := json.Unmarshal(script.Env, &scriptEnv); err != nil {
				return nil, err
			}
		}
		row["script"] = fiber.Map{"code": code, "shell": script.Shell, "run_as_user": script.RunAsUser, "env_vars": scriptEnv, "script_hash": script.ScriptHash}
		if row["check_type"] == "script" {
			encoded, err := json.Marshal(row["script_args"])
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(encoded, &args); err != nil {
				return nil, err
			}
			encoded, err = json.Marshal(row["env_vars"])
			if err != nil {
				return nil, err
			}
			if err := json.Unmarshal(encoded, &env); err != nil {
				return nil, err
			}
			resolve := newScriptValueResolver(db, "agent", agentPK)
			args, err = expandScriptArgs(args, script.Shell, resolve)
			if err != nil {
				return nil, scriptExpansionFailure(err)
			}
			env, err = expandScriptEnv(env, script.Shell, resolve)
			if err != nil {
				return nil, scriptExpansionFailure(err)
			}
		}
	} else if row["check_type"] == "script" {
		return nil, errors.New("script check missing script")
	}
	row["script_args"], row["env_vars"] = args, env
	return row, nil
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
