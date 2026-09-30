package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

type backupHookRef struct {
	ScriptID int64 `json:"script_id"`
	Timeout  int   `json:"timeout"`
}

type backupHooks struct {
	Pre        *backupHookRef `json:"pre,omitempty"`
	Post       *backupHookRef `json:"post,omitempty"`
	PreFailure string         `json:"pre_failure"`
	PostWhen   string         `json:"post_when"`
}

func parseBackupHooks(raw json.RawMessage) (backupHooks, error) {
	h := backupHooks{PreFailure: "abort", PostWhen: "always"}
	if len(raw) == 0 {
		return h, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if string(raw) == "null" || d.Decode(&h) != nil || d.Decode(new(any)) != io.EOF {
		return h, errors.New("Ungültige Skripteinstellungen.")
	}
	if (h.PreFailure != "abort" && h.PreFailure != "continue") || (h.PostWhen != "always" && h.PostWhen != "success") {
		return h, errors.New("Ungültiges Fehler- oder Abschlussverhalten.")
	}
	for _, ref := range []*backupHookRef{h.Pre, h.Post} {
		if ref != nil && (ref.ScriptID < 1 || ref.Timeout < 1 || ref.Timeout > 180) {
			return h, errors.New("Skript und Zeitlimit von 1 bis 180 Sekunden auswählen.")
		}
	}
	return h, nil
}

func backupHasHooks(raw json.RawMessage) bool {
	h, err := parseBackupHooks(raw)
	return err != nil || h.Pre != nil || h.Post != nil
}

// Bodies and expanded variables are sent to the source agent only, never stored
// in the profile or returned in the backup history.
func (s *Server) backupHookPayload(tx *gorm.DB, agentID int64, raw json.RawMessage) (map[string]any, error) {
	h, err := parseBackupHooks(raw)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"pre_failure": h.PreFailure, "post_when": h.PostWhen}
	for _, item := range []struct {
		phase string
		ref   *backupHookRef
	}{{"pre", h.Pre}, {"post", h.Post}} {
		if item.ref == nil {
			continue
		}
		var script struct {
			ID                      int64
			Name, Shell, ScriptBody string
			RunAsUser               bool
			Args, Env               json.RawMessage
		}
		err := tx.Raw(`SELECT s.id,s.name,s.shell,s.script_body,s.run_as_user,to_jsonb(s.args) AS args,to_jsonb(s.env_vars) AS env
		 FROM scripts_script s JOIN agents_agent a ON a.id=? WHERE s.id=? AND a.plat=ANY(s.supported_platforms)`, agentID, item.ref.ScriptID).Take(&script).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("Skript %d fehlt oder unterstützt das Betriebssystem nicht.", item.ref.ScriptID)
		}
		if err != nil {
			return nil, err
		}
		if script.RunAsUser {
			return nil, errors.New("Backup-Skripte müssen im Agent-Dienstkonto laufen; Benutzerskripte werden nicht unterstützt.")
		}
		if strings.TrimSpace(script.ScriptBody) == "" {
			return nil, errors.New("Das ausgewählte Skript ist leer.")
		}
		resolve := newScriptValueResolver(tx, "agent", agentID)
		args, err := expandScriptArgs(backupList(script.Args), script.Shell, resolve)
		if err != nil {
			return nil, errors.New("Skriptargumente konnten nicht aufgelöst werden.")
		}
		env, err := expandScriptEnv(backupList(script.Env), script.Shell, resolve)
		if err != nil {
			return nil, errors.New("Skriptvariablen konnten nicht aufgelöst werden.")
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
			return nil, errors.New("Skriptbausteine konnten nicht aufgelöst werden.")
		}
		out[item.phase] = map[string]any{"script_id": script.ID, "name": script.Name, "code": code, "shell": script.Shell,
			"args": args, "env_vars": env, "timeout": item.ref.Timeout,
			"nushell_enable_config": s.NushellEnableConfig, "deno_default_permissions": s.DenoDefaultPermissions}
	}
	return out, nil
}

func (s *Server) backupRequireHooks(ctx context.Context, agent string) error {
	if s.NATS != nil {
		reply, err := s.NATS.Request(ctx, agent, map[string]any{"func": "backup_capabilities"}, 5*time.Second)
		if caps, ok := reply.(map[string]any); err == nil && ok && caps["backup_hooks"] == true {
			return nil
		}
	}
	return fiber.NewError(409, "Vor-/Nach-Skripte benötigen einen erreichbaren Agenten mit backup_hooks-Unterstützung. Bitte Agent aktualisieren.")
}

type backupHookResult struct {
	Phase    string `json:"phase"`
	ScriptID int64  `json:"script_id"`
	Name     string `json:"name"`
	Status   string `json:"status"`
	ExitCode int    `json:"exit_code"`
}

func backupHookResults(raw json.RawMessage) (json.RawMessage, error) {
	var results []backupHookResult
	if len(raw) > 4096 || json.Unmarshal(raw, &results) != nil || results == nil || len(results) > 2 {
		return nil, errors.New("Ungültige Skriptergebnisse.")
	}
	seen := map[string]bool{}
	for _, r := range results {
		if (r.Phase != "pre" && r.Phase != "post") || seen[r.Phase] || r.ScriptID < 1 || len(r.Name) > 1000 || (r.Status != "success" && r.Status != "failed" && r.Status != "running" && r.Status != "skipped") {
			return nil, errors.New("Ungültiges Skriptergebnis.")
		}
		seen[r.Phase] = true
	}
	return json.Marshal(results)
}
