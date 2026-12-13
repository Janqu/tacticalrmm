package httpapi

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

// Only these handlers: their 400/409 texts are fixed validation messages, never
// agent output, scripts or credentials.
var mcpBackupDetailPath = regexp.MustCompile(`^/qdt_backup/(profiles/([0-9]+/(start/)?)?|runs/[0-9]+/(restore|verify)/)$`)

func mcpBackupDetail(method, path string, code int, body []byte) string {
	if method == "GET" || (code != 400 && code != 409) || !mcpBackupDetailPath.MatchString(path) {
		return ""
	}
	runes := []rune(string(body))
	if len(runes) > 600 {
		runes = runes[:600]
	}
	return ": " + string(runes)
}

func mcpBackupText(value any, limit int) string {
	text, _ := value.(string)
	if runes := []rune(text); len(runes) > limit {
		text = string(runes[:limit]) + "…"
	}
	return text
}

// Overview plus the agents without any active profile, worst first.
func mcpBackupOverview(a map[string]any, call mcpAPICall) (any, error) {
	value, err := call("GET", "/qdt_backup/overview/", nil, nil)
	if err != nil {
		return nil, err
	}
	overview, _ := value.(map[string]any)
	raw, err := call("GET", "/qdt_backup/profiles/", nil, nil)
	if err != nil {
		return nil, err
	}
	agents, err := call("GET", "/agents/", nil, nil)
	if err != nil {
		return nil, err
	}
	fleet, err := mcpBackupFleet(call)
	if err != nil {
		return nil, err
	}
	client, _ := a["client"].(string)
	inClient := func(name any) bool { return client == "" || strings.EqualFold(fmt.Sprint(name), client) }
	protected := mcpBackupControlProtected(fleet)
	profiles := map[string]map[string]any{}
	for _, p := range mcpRows(raw) {
		profiles[fmt.Sprint(p["id"])] = p
		if p["archived_at"] == nil && p["enabled"] == true {
			protected[fmt.Sprint(p["agent"])] = true
		}
	}
	counts := map[string]int{}
	rows := []map[string]any{}
	list, _ := overview["profiles"].([]any)
	for _, item := range list {
		p, _ := item.(map[string]any)
		if p == nil || !inClient(p["client"]) {
			continue
		}
		latest, _ := p["latest"].(map[string]any)
		reasons := []string{}
		state := "ok"
		switch {
		case p["enabled"] != true:
			state = "paused"
		case latest == nil:
			state = "never_run"
		case latest["health"] == "failed":
			state = "failed"
		case p["overdue_at"] != nil:
			state = "overdue"
		case latest["health"] == "warning":
			state = "warning"
		case latest["health"] == "active":
			state = "running"
		}
		if p["recovery_ready"] != true {
			reasons = append(reasons, "recovery_key_not_secured")
		}
		if text := mcpBackupText(p["schedule_error"], 200); text != "" {
			reasons = append(reasons, "schedule_error: "+text)
		}
		counts[state]++
		if a["attention_only"] == true && (state == "ok" || state == "running") && len(reasons) == 0 {
			continue
		}
		row := mcpFields(p, "id name client site enabled recovery_ready overdue_at")
		row["hostname"], row["state"], row["reasons"], row["source"] = p["agent"], state, reasons, "legacy"
		if full := profiles[fmt.Sprint(p["id"])]; full != nil {
			row["agent_id"], row["next_run_at"], row["version"] = full["agent"], full["next_run_at"], full["version"]
		}
		if latest != nil {
			run := mcpFields(latest, "id status health created_at finished_at verification_status verification_at")
			run["error"] = mcpBackupText(latest["error"], 400)
			run["replica_error"] = mcpBackupText(latest["replica_error"], 400)
			row["latest_run"] = run
		}
		rows = append(rows, row)
	}
	control, sites := mcpBackupControlOverview(fleet)
	agentClient := map[string]any{}
	for _, agent := range mcpRows(agents) {
		agentClient[fmt.Sprint(agent["agent_id"])] = agent["client_name"]
	}
	for _, row := range control {
		if !inClient(agentClient[fmt.Sprint(row["agent_id"])]) {
			continue
		}
		counts[fmt.Sprint(row["state"])]++
		if a["attention_only"] == true && len(mcpBackupAttention([]map[string]any{row})) == 0 {
			continue
		}
		rows = append(rows, row)
	}
	unprotected, total := []map[string]any{}, 0
	for _, agent := range mcpRows(agents) {
		if protected[fmt.Sprint(agent["agent_id"])] || !inClient(agent["client_name"]) {
			continue
		}
		if total++; total <= 100 {
			unprotected = append(unprotected, mcpFields(agent, "agent_id hostname client_name site_name status plat monitoring_type"))
		}
	}
	return map[string]any{"counts": counts, "profiles": rows, "unprotected_total": total, "unprotected_agents": unprotected, "control_sites": sites,
		"note": "source=control: profile of a protection plan on the backup controller (site_id needed for its tools). source=legacy: former RMM-native profile, read-only except pausing and archiving. Unprotected means neither an enabled legacy profile nor a controller profile. Backups made by other products are not visible here."}, nil
}

// Read-only preflight: everything a restore needs, without touching an agent.
func mcpBackupRecovery(a map[string]any, call mcpAPICall) (any, error) {
	base, profileID := "/qdt_backup/", fmt.Sprint(a["profile_id"])
	raw, err := call("GET", base+"profiles/", nil, nil)
	if err != nil {
		return nil, err
	}
	var profile map[string]any
	for _, p := range mcpRows(raw) {
		if fmt.Sprint(p["id"]) == profileID {
			profile = p
		}
	}
	raw, err = call("GET", base+"runs/", url.Values{"profile": {profileID}, "limit": {"500"}}, nil)
	if err != nil {
		return nil, err
	}
	var run map[string]any
	for _, r := range mcpRows(raw) {
		if wanted := a["run_id"]; (wanted == nil && r["status"] == "success") || (wanted != nil && fmt.Sprint(r["id"]) == fmt.Sprint(wanted)) {
			run = r
			break
		}
	}
	raw, err = call("GET", base+"recovery-agents/", url.Values{"profile": {profileID}}, nil)
	if err != nil {
		return nil, err
	}
	agents := mcpRows(raw)
	source := "primary"
	if a["source"] == "replica" {
		source = "replica"
	}
	blockers, warnings := []string{}, []string{}
	if profile == nil {
		blockers = append(blockers, "Profile not found or not visible.")
	}
	out := map[string]any{"source": source, "recovery_agents": agents}
	sourceRegistered := false
	if profile != nil {
		out["profile"] = mcpFields(profile, "id name agent agent_hostname source_agent source_hostname archived_at recovery_ready enabled version")
		for _, agent := range agents {
			if agent["agent_id"] == profile["source_agent"] {
				sourceRegistered = true
			}
		}
		if profile["recovery_ready"] != true {
			if sourceRegistered {
				warnings = append(warnings, "Recovery key is not secured in the RMM; it only exists on agents already holding it. Secure it in the RMM UI now.")
			} else {
				warnings = append(warnings, "Source agent is gone and no key file is stored. Restore needs an agent already holding the key or an externally saved key file plus password, imported in the RMM UI.")
			}
		}
	}
	out["source_agent_registered"] = sourceRegistered
	switch {
	case run == nil:
		blockers = append(blockers, "No matching recovery point among the latest 500 runs.")
	case run["status"] != "success":
		blockers = append(blockers, "Selected run is not successful and cannot be restored.")
	default:
		out["run"] = mcpFields(run, "id created_at finished_at files bytes_total replica_status vss_result")
		if source == "replica" && run["replica_status"] != "success" {
			blockers = append(blockers, "Second copy of this run is not complete.")
		}
		checks, err := call("GET", fmt.Sprintf("%sruns/%v/restores/", base, run["id"]), url.Values{"operation": {"verify"}, "source": {source}}, nil)
		if err != nil {
			return nil, err
		}
		rows := mcpRows(checks)
		if len(rows) == 0 {
			warnings = append(warnings, "This recovery point has never been integrity-checked from this source.")
		} else {
			out["last_verification"] = mcpFields(rows[0], "id status files updated_at")
			if rows[0]["status"] != "success" {
				warnings = append(warnings, "Latest integrity check is not successful.")
			}
		}
	}
	if len(agents) == 0 {
		blockers = append(blockers, "No recovery agent is visible for this customer.")
	}
	out["blockers"], out["warnings"] = blockers, warnings
	out["note"] = "No agent was contacted: check reachability with ping_agent, then browse_backup_files proves that the target holds the key. A different target needs copy_backup_key while the source is online. An integrity check is not a restore test."
	return out, nil
}

func mcpBackupPlanOptions(a map[string]any, call mcpAPICall) (any, error) {
	agentID := fmt.Sprint(a["agent_id"])
	value, err := call("GET", "/agents/"+url.PathEscape(agentID)+"/", nil, nil)
	if err != nil {
		return nil, err
	}
	agent, _ := value.(map[string]any)
	existing, err := call("GET", "/qdt_backup/profiles/", url.Values{"agent": {agentID}}, nil)
	if err != nil {
		return nil, err
	}
	profiles := []map[string]any{}
	for _, p := range mcpRows(existing) {
		profiles = append(profiles, mcpFields(p, "id name paths excludes enabled archived_at schedule next_run_at retention_mode retention_days retention_versions storage storage_name replica_hostname vss_mode recovery_ready version"))
	}
	destinations, err := call("GET", "/qdt_backup/destinations/", url.Values{"source": {agentID}}, nil)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"agent": mcpFields(agent, "agent_id hostname client site_name status plat version operating_system time_zone"),
		"existing_profiles": profiles, "second_copy_destinations": destinations, "vss_possible": agent["plat"] == "windows"}
	// Storage names need an additional role grant; the plan itself does not.
	storages, err := executeMCPBackup("list_backup_storages", map[string]any{}, call)
	if err == nil {
		out["storages"] = storages
	} else if strings.HasSuffix(err.Error(), "returned 403") {
		out["storages_unavailable"] = "Role may not read storage settings; omit storage to use the default."
	} else {
		return nil, err
	}
	plans, err := call("GET", mcpBackupControlBase+"plans/", nil, nil)
	if err != nil {
		return nil, err
	}
	summary := []map[string]any{}
	for _, plan := range mcpRows(plans) {
		row := mcpFields(plan, "id name version can_manage limited")
		members, _ := plan["members"].([]any)
		row["member_count"] = len(members)
		for _, item := range members {
			if m, _ := item.(map[string]any); m != nil && m["agent_id"] == agentID {
				row["contains_device"] = true
			}
		}
		summary = append(summary, row)
	}
	out["protection_plans"] = summary
	out["next_steps"] = "New backups use protection plans on the backup controller. Pick a plan from protection_plans (or create one with save_backup_plan after showing it to the user), then add_backup_plan_member. existing_profiles are legacy RMM profiles: read-only, pause them once the plan has run."
	return out, nil
}
