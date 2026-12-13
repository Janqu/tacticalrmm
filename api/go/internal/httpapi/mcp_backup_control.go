package httpapi

import (
	"fmt"
	"net/url"
	"regexp"

	"github.com/google/uuid"
)

// Backup tools speak to protection plans and controller profiles through the RMM bridge
// (/qdt_backup/control/...), so RMM roles and site scope stay in charge. Profiles of the
// former RMM-native backup stay readable during the move; their only writes are pausing
// and archiving, which keep a device from being backed up twice.

const mcpBackupControlBase = "/qdt_backup/control/"

var mcpBackupUUID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

var mcpBackupLegacyLocked = fmt.Errorf("Legacy RMM backup profiles are read-only (409): add the device to a protection plan with add_backup_plan_member instead; a legacy profile can only be paused (enabled=false) or archived")

// mcpIdempotentBody makes mcpAPI send an Idempotency-Key, which controller writes require.
type mcpIdempotentBody struct {
	Key  string
	Data any
}

func mcpBackupIsControlProfile(a map[string]any) bool {
	id, _ := a["profile_id"].(string)
	return mcpBackupUUID.MatchString(id)
}

// mcpBackupSite returns the escaped site of a controller call; run ids alone do not say
// which controller holds them.
func mcpBackupSite(a map[string]any) (string, bool) {
	value, ok := a["site_id"]
	if !ok || value == nil {
		return "", false
	}
	return url.PathEscape(fmt.Sprint(value)), true
}

func mcpBackupSource(rows []map[string]any, source string) []map[string]any {
	for _, row := range rows {
		row["source"] = source
	}
	return rows
}

func mcpBackupFleet(call mcpAPICall) ([]map[string]any, error) {
	raw, err := call("GET", mcpBackupControlBase+"fleet/", nil, nil)
	if err != nil {
		return nil, err
	}
	return mcpRows(raw), nil
}

// Controller profiles and runs of all visible sites, each tagged with its site.
func mcpBackupFleetRows(fleet []map[string]any, key string) []map[string]any {
	out := []map[string]any{}
	for _, site := range fleet {
		list, _ := site[key].([]any)
		for _, item := range list {
			if row, ok := item.(map[string]any); ok {
				row["site_id"], row["source"] = site["site_id"], "control"
				out = append(out, row)
			}
		}
	}
	return out
}

func mcpBackupControlProfiles(a map[string]any, call mcpAPICall) (any, error) {
	legacy, err := call("GET", "/qdt_backup/profiles/", mcpQuery(a, map[string]string{"agent_id": "agent"}), nil)
	if err != nil {
		return nil, err
	}
	fleet, err := mcpBackupFleet(call)
	if err != nil {
		return nil, err
	}
	agent, _ := a["agent_id"].(string)
	out := mcpBackupSource(mcpRows(legacy), "legacy")
	for _, row := range mcpBackupFleetRows(fleet, "profiles") {
		if agent == "" || row["agent_id"] == agent {
			out = append(out, mcpFields(row, "id name agent_id repo_id paths excludes storage_mode vss_mode created_at site_id source"))
		}
	}
	return out, nil
}

func mcpBackupControlRuns(a map[string]any, call mcpAPICall) (any, error) {
	keep := func(row map[string]any) bool {
		for key, field := range map[string]string{"agent_id": "agent_id", "profile_id": "profile_id"} {
			if want, ok := a[key]; ok && want != nil && fmt.Sprint(row[field]) != fmt.Sprint(want) {
				return false
			}
		}
		return true
	}
	limit := 50
	if value, ok := a["limit"].(float64); ok && value > 0 {
		limit = int(value)
	}
	control := []map[string]any{}
	if site, ok := mcpBackupSite(a); ok {
		raw, err := call("GET", mcpBackupControlBase+"sites/"+site+"/runs/", nil, nil)
		if err != nil {
			return nil, err
		}
		for _, row := range mcpRows(raw) {
			row["site_id"], row["source"] = a["site_id"], "control"
			control = append(control, row)
		}
	} else {
		fleet, err := mcpBackupFleet(call)
		if err != nil {
			return nil, err
		}
		control = mcpBackupFleetRows(fleet, "runs")
	}
	out := []map[string]any{}
	for _, row := range control {
		if keep(row) && len(out) < limit {
			delete(row, "profile_snapshot")
			out = append(out, row)
		}
	}
	if mcpBackupIsControlProfile(a) {
		return out, nil
	}
	legacy, err := call("GET", "/qdt_backup/runs/", mcpQuery(a, map[string]string{"agent_id": "agent", "profile_id": "profile", "limit": "limit", "archived": "archived"}), nil)
	if err != nil {
		return nil, err
	}
	return append(mcpBackupSource(mcpRows(legacy), "legacy"), out...), nil
}

func mcpQuery(a map[string]any, mapping map[string]string) url.Values {
	q := url.Values{}
	for key, target := range mapping {
		if value, ok := a[key]; ok && value != nil {
			q.Set(target, fmt.Sprint(value))
		}
	}
	return q
}

// executeMCPBackupControl handles the controller side; handled=false falls back to the
// legacy routes.
func executeMCPBackupControl(name string, a map[string]any, call mcpAPICall) (result any, handled bool, err error) {
	esc := func(key string) string { return url.PathEscape(fmt.Sprint(a[key])) }
	write := func(method, path string, body any) (any, error) {
		return call(method, mcpBackupControlBase+path, nil, mcpIdempotentBody{Key: uuid.NewString(), Data: body})
	}
	site, siteGiven := mcpBackupSite(a)
	switch name {
	case "list_backup_plans":
		if id, ok := a["plan_id"]; ok && id != nil {
			result, err = call("GET", mcpBackupControlBase+"plans/"+esc("plan_id")+"/", nil, nil)
		} else {
			result, err = call("GET", mcpBackupControlBase+"plans/", nil, nil)
		}
		return result, true, err
	case "save_backup_plan":
		body := mcpFields(a, "name settings")
		if id, ok := a["plan_id"]; ok && id != nil {
			body["version"] = a["expected_version"]
			result, err = write("PUT", "plans/"+esc("plan_id")+"/", body)
		} else {
			result, err = write("POST", "plans/", body)
		}
		return result, true, err
	case "add_backup_plan_member":
		member := "plans/" + esc("plan_id") + "/members/" + esc("agent_id") + "/"
		if _, err = write("PUT", member, map[string]any{}); err != nil {
			return nil, true, err
		}
		if a["apply"] == false {
			return map[string]any{"added": true, "applied": false}, true, nil
		}
		result, err = write("POST", member+"apply/", map[string]any{})
		return result, true, err
	case "apply_backup_plan":
		result, err = write("POST", "plans/"+esc("plan_id")+"/members/"+esc("agent_id")+"/apply/", map[string]any{})
		return result, true, err
	case "remove_backup_plan_member":
		result, err = write("DELETE", "plans/"+esc("plan_id")+"/members/"+esc("agent_id")+"/", map[string]any{})
		return result, true, err
	case "list_backup_profiles":
		result, err = mcpBackupControlProfiles(a, call)
		return result, true, err
	case "list_backup_runs":
		result, err = mcpBackupControlRuns(a, call)
		return result, true, err
	case "get_backup_key_status":
		result, err = call("GET", mcpBackupControlBase+"sites/"+site+"/profiles/"+esc("profile_id")+"/key-status/", nil, nil)
		return result, true, err
	case "create_backup_profile", "start_backup", "update_backup_profile", "archive_backup_profile":
		if !mcpBackupIsControlProfile(a) {
			return mcpBackupLegacyWrite(name, a)
		}
		if !siteGiven {
			return nil, true, fmt.Errorf("site_id is required for a controller profile")
		}
		if name != "start_backup" {
			return nil, true, fmt.Errorf("Controller profiles follow their protection plan: change the plan with save_backup_plan and apply it")
		}
		result, err = write("POST", "sites/"+site+"/profiles/"+esc("profile_id")+"/runs/", map[string]any{})
		return result, true, err
	}
	if !siteGiven {
		return nil, false, nil
	}
	sitePath := "sites/" + site + "/"
	switch name {
	case "cancel_backup":
		result, err = write("POST", sitePath+"runs/"+esc("run_id")+"/cancel/", map[string]any{})
	case "restore_backup", "verify_backup":
		body := map[string]any{"kind": "verify", "agent_id": a["target_agent"], "source_location": a["source_location"]}
		if name == "restore_backup" {
			body["kind"], body["paths"] = "restore", a["paths"]
			if a["target"] == "original" {
				body["target"], body["conflict"] = "original", a["conflict"]
			} else {
				body["restore_path"] = a["destination"]
			}
		}
		result, err = write("POST", sitePath+"runs/"+esc("run_id")+"/recovery/", body)
	case "browse_backup_files":
		body := map[string]any{"agent_id": a["target_agent"], "source_location": a["source_location"]}
		if query, _ := a["query"].(string); query != "" {
			body["query"] = query
			result, err = write("POST", sitePath+"runs/"+esc("run_id")+"/search/", body)
		} else {
			body["path"], body["cursor"] = a["folder"], a["cursor"]
			result, err = write("POST", sitePath+"runs/"+esc("run_id")+"/browse/", body)
		}
	case "copy_backup_key":
		// The password protects the key package on the way to the recovery agent; it is
		// never returned and the key itself never passes through MCP.
		result, err = write("POST", sitePath+"runs/"+esc("run_id")+"/recovery-key/", mcpFields(map[string]any{"agent_id": a["target_agent"], "source_location": a["source_location"], "password": a["password"]}, "agent_id source_location password"))
	case "list_backup_destinations":
		result, err = call("GET", mcpBackupControlBase+sitePath+"nodes/", nil, nil)
	case "check_backup_recovery":
		if !mcpBackupIsControlProfile(a) {
			return nil, false, nil
		}
		result, err = mcpBackupControlRecovery(a, site, call)
	default:
		return nil, false, nil
	}
	return result, true, err
}

func mcpBackupLegacyWrite(name string, a map[string]any) (any, bool, error) {
	switch name {
	case "archive_backup_profile":
		return nil, false, nil
	case "update_backup_profile":
		for key := range a {
			if key != "profile_id" && key != "expected_version" && key != "site_id" && !(key == "enabled" && a[key] == false) {
				return nil, true, mcpBackupLegacyLocked
			}
		}
		if a["enabled"] != false {
			return nil, true, mcpBackupLegacyLocked
		}
		return nil, false, nil
	}
	return nil, true, mcpBackupLegacyLocked
}

// Read-only preflight for a controller profile: proof comes from the recovery status the
// RMM keeps per profile, the restore point from the controller runs.
func mcpBackupControlRecovery(a map[string]any, site string, call mcpAPICall) (any, error) {
	profile := url.PathEscape(fmt.Sprint(a["profile_id"]))
	status, err := call("GET", mcpBackupControlBase+"sites/"+site+"/profiles/"+profile+"/recovery-status/", nil, nil)
	if err != nil {
		return nil, err
	}
	raw, err := call("GET", mcpBackupControlBase+"sites/"+site+"/runs/", nil, nil)
	if err != nil {
		return nil, err
	}
	var run map[string]any
	for _, r := range mcpRows(raw) {
		if fmt.Sprint(r["profile_id"]) != fmt.Sprint(a["profile_id"]) || r["task"] != nil {
			continue
		}
		if wanted := a["run_id"]; (wanted == nil && r["status"] == "uploaded") || (wanted != nil && fmt.Sprint(r["id"]) == fmt.Sprint(wanted)) {
			run = r
			break
		}
	}
	blockers, warnings := []string{}, []string{}
	out := map[string]any{"source": "control", "site_id": a["site_id"], "recovery_status": status}
	if run == nil {
		blockers = append(blockers, "No matching recovery point among the visible controller runs.")
	} else {
		out["run"] = mcpFields(run, "id status created_at finished_at bytes_uploaded trigger")
		if run["status"] != "uploaded" {
			blockers = append(blockers, "Selected run is not successful and cannot be restored.")
		}
	}
	if s, ok := status.(map[string]any); ok {
		if s["latest_backup_verified"] != true {
			warnings = append(warnings, "The latest backup has not been verified.")
		}
		if s["last_restored"] == nil {
			warnings = append(warnings, "No restore of this profile has succeeded yet.")
		}
	}
	out["blockers"], out["warnings"] = blockers, warnings
	out["note"] = "No agent was contacted. A recovery agent other than the source needs the key: copy_backup_key with site_id and a key password. verify_backup is an integrity check, not a restore test."
	return out, nil
}

// Agents covered by any controller profile, for the unprotected list.
func mcpBackupControlProtected(fleet []map[string]any) map[string]bool {
	protected := map[string]bool{}
	for _, row := range mcpBackupFleetRows(fleet, "profiles") {
		protected[fmt.Sprint(row["agent_id"])] = true
	}
	return protected
}

func mcpBackupControlOverview(fleet []map[string]any) (rows []map[string]any, sites []map[string]any) {
	alerts := map[string][]string{}
	for _, alert := range mcpBackupFleetRows(fleet, "alerts") {
		id := fmt.Sprint(alert["profile_id"])
		alerts[id] = append(alerts[id], fmt.Sprint(alert["kind"]))
	}
	latest := map[string]map[string]any{}
	for _, run := range mcpBackupFleetRows(fleet, "runs") {
		id := fmt.Sprint(run["profile_id"])
		if run["task"] != nil {
			continue
		}
		if current, ok := latest[id]; !ok || fmt.Sprint(run["created_at"]) > fmt.Sprint(current["created_at"]) {
			latest[id] = run
		}
	}
	for _, p := range mcpBackupFleetRows(fleet, "profiles") {
		id := fmt.Sprint(p["id"])
		row := mcpFields(p, "id name agent_id site_id source")
		state := "ok"
		if run := latest[id]; run == nil {
			state = "never_run"
		} else {
			row["latest_run"] = mcpFields(run, "id status created_at finished_at")
			switch run["status"] {
			case "failed", "canceled":
				state = "failed"
			case "queued", "running":
				state = "running"
			}
		}
		if len(alerts[id]) > 0 && state == "ok" {
			state = "warning"
		}
		row["state"], row["reasons"] = state, append([]string{}, alerts[id]...)
		rows = append(rows, row)
	}
	for _, site := range fleet {
		sites = append(sites, mcpFields(site, "site_id state"))
	}
	return rows, sites
}

func mcpBackupStatusCount(rows []map[string]any, counts map[string]int) {
	for _, row := range rows {
		counts[fmt.Sprint(row["state"])]++
	}
}

func mcpBackupAttention(rows []map[string]any) []map[string]any {
	out := []map[string]any{}
	for _, row := range rows {
		reasons, _ := row["reasons"].([]string)
		if (row["state"] == "ok" || row["state"] == "running") && len(reasons) == 0 {
			continue
		}
		out = append(out, row)
	}
	return out
}
