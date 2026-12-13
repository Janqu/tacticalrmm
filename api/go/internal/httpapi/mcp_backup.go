package httpapi

import (
	"encoding/json"
	"fmt"
	"net/url"
)

func executeMCPBackup(name string, a map[string]any, call mcpAPICall) (any, error) {
	base := "/qdt_backup/"
	id := func(key string) string { return url.PathEscape(fmt.Sprint(a[key])) }
	query := func(mapping map[string]string) url.Values {
		q := url.Values{}
		for key, target := range mapping {
			if value, ok := a[key]; ok && value != nil {
				q.Set(target, fmt.Sprint(value))
			}
		}
		return q
	}
	get := func(path string, q url.Values) (any, error) { return call("GET", base+path, q, nil) }
	post := func(path string, data any) (any, error) { return call("POST", base+path, nil, data) }
	if result, handled, err := executeMCPBackupControl(name, a, call); handled {
		return result, err
	}
	switch name {
	case "get_backup_overview":
		return mcpBackupOverview(a, call)
	case "check_backup_recovery":
		return mcpBackupRecovery(a, call)
	case "get_backup_plan_options":
		return mcpBackupPlanOptions(a, call)
	case "list_backup_profiles":
		return get("profiles/", query(map[string]string{"agent_id": "agent"}))
	case "list_backup_runs":
		return get("runs/", query(map[string]string{"agent_id": "agent", "profile_id": "profile", "limit": "limit", "archived": "archived"}))
	case "list_backup_storages":
		standard, err := get("s3/", nil)
		if err != nil {
			return nil, err
		}
		named, err := get("storages/", nil)
		if err != nil {
			return nil, err
		}
		// Credentials stay in the RMM settings, including access-key identifiers.
		fields := "id name enabled endpoint region bucket prefix secret_key_set version configured"
		clean := []map[string]any{}
		for _, row := range mcpRows(named) {
			clean = append(clean, mcpFields(row, fields))
		}
		if row, ok := standard.(map[string]any); ok {
			standard = mcpFields(row, fields)
		}
		return map[string]any{"standard": standard, "storages": clean}, nil
	case "get_backup_storage_stats":
		return get("storage/", nil)
	case "list_backup_destinations":
		return get("destinations/", query(map[string]string{"source_agent": "source"}))
	case "list_backup_recovery_agents":
		return get("recovery-agents/", query(map[string]string{"profile_id": "profile"}))
	case "list_backup_restores":
		return get("runs/"+id("run_id")+"/restores/", query(map[string]string{"operation": "operation", "source": "source"}))
	case "list_backup_sources":
		return post("agents/"+id("agent_id")+"/sources/", map[string]any{})
	case "browse_backup_source":
		return post("agents/"+id("agent_id")+"/browse/", mcpFields(a, "path"))
	case "browse_backup_files", "preview_backup_file":
		body := mcpFields(a, "target_agent source path query folder offset")
		body["operation"] = "list"
		if name == "preview_backup_file" {
			body["operation"] = "content"
		} else {
			body["view"] = "tree"
		}
		return post("runs/"+id("run_id")+"/inspect/", body)
	case "create_backup_profile", "update_backup_profile":
		body := mcpFields(a, "agent name paths excludes enabled retention_mode retention_days retention_versions storage replica_agent replica_path replica_mode hooks vss_mode expected_version")
		if storage, present := a["storage"]; present {
			body["storage"] = storage
		}
		if schedule, ok := a["schedule"]; ok {
			raw, err := json.Marshal(schedule)
			if err != nil {
				return nil, err
			}
			body["schedule"] = string(raw)
		}
		if size, ok := a["block_size_kib"].(float64); ok {
			body["chunk_bytes"] = int64(size) * 1024
		}
		if name == "create_backup_profile" {
			return post("profiles/", body)
		}
		if len(body) == 1 {
			return nil, fmt.Errorf("No profile changes supplied")
		}
		return call("PATCH", base+"profiles/"+id("profile_id")+"/", nil, body)
	case "start_backup":
		return post("profiles/"+id("profile_id")+"/start/", map[string]any{})
	case "cancel_backup":
		return post("runs/"+id("run_id")+"/cancel/", map[string]any{})
	case "restore_backup":
		return post("runs/"+id("run_id")+"/restore/", mcpFields(a, "target_agent source paths destination"))
	case "verify_backup":
		return post("runs/"+id("run_id")+"/verify/", mcpFields(a, "target_agent source"))
	case "cancel_backup_restore":
		return post("restores/"+id("restore_id")+"/cancel/", map[string]any{})
	case "save_backup_destination":
		return post("destinations/", mcpFields(a, "agent name path lan_address"))
	case "test_backup_destination":
		return post("destinations/"+id("destination_id")+"/test/", map[string]any{"source": a["source_agent"], "mode": a["mode"]})
	case "copy_backup_key":
		return post("profiles/"+id("profile_id")+"/key/", map[string]any{"operation": "copy", "target_agent": a["target_agent"]})
	case "archive_backup_profile":
		return post("profiles/"+id("profile_id")+"/archive/", map[string]any{})
	default:
		return nil, fmt.Errorf("Unknown backup tool")
	}
}
