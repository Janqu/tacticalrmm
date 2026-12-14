// Command upgrade-database previews or upgrades the local Compose database.
// Run from the repository root. It never schedules jobs or targets a remote DB.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var migrations = []string{
	"006_email_delivery_queue.sql", "007_inventory_digest.sql", "008_push_delivery_queue.sql",
	"009_windows_task_sync_claim.sql", "010_scheduled_task_claim.sql", "011_snmp_alert_context.sql",
	"023_mdm.sql", "024_mdm_android.sql", "025_mdm_token_revocation.sql",
	"027_agent_callback_completion.sql", "028_hardware_checks.sql",
	"030_usb_control.sql", "031_legacy_report_delivery.sql",
	"032_sms_delivery_queue.sql", "033_alert_action_queue.sql",
	"034_policy_sync.sql", "035_mesh_health.sql",
	"036_agent_recovery.sql", "037_agent_removal.sql",
	"038_remote_control.sql",
	"039_usb_events.sql", "040_usb_monitor.sql",
	"042_inventory_floorplans.sql",
	"043_inventory_placement_icon.sql",
	"044_inventory_racks.sql",
	"045_mcp_permissions.sql",
	"046_mcp_oauth.sql",
	"047_agent_setup.sql",
	"048_remote_permissions.sql",
	"049_rustdesk.sql",
	"050_agent_setup_devices.sql",
	"051_service_desk.sql",
	"052_account_security.sql",
	"053_patch_transactions.sql",
	"054_remediation_confirmation.sql",
	"055_service_desk_portal.sql",
	"056_remediation_outbox.sql",
	"057_remediation_outbox_status.sql",
	"058_remediation_outbox_alerts.sql",
	"059_service_desk_workflow.sql",
	"060_service_desk_templates.sql",
	"061_floorplan_backgrounds.sql",
	"061_service_desk_whatsapp.sql",
	"062_service_desk_providers.sql",
	"063_documentation_revisions.sql",
	"064_documentation_word.sql",
	"064_service_desk_media.sql",
	"065_service_desk_reply_channel.sql",
	"066_service_desk_saved_views.sql",
	"067_service_portal_screenshots.sql",
	"068_service_desk_work_time.sql",
	"069_service_portal_registration.sql",
	"070_service_device_sessions.sql",
	"071_service_rmm_tickets.sql",
	"072_automation_flows.sql",
	"073_automation_flow_debug.sql",
	"074_automation_flow_intent.sql",
	"075_service_time_entries.sql",
	"076_documentation_visibility.sql",
	"077_ticket_manager_role.sql",
	"078_automation_flow_queue.sql",
	"079_automation_flow_pause_request.sql",
	"080_siem.sql",
	"081_siem_site_mutes.sql",
	"082_mcp_flow_approval.sql",
	"083_service_desk_sla.sql",
	"084_service_desk_links.sql",
	"085_service_desk_assignment.sql",
	"086_service_desk_watchers_csat.sql",
	"087_service_desk_rustdesk.sql",
	"088_service_desk_macros.sql",
	"089_service_desk_recurring.sql",
	"090_rustdesk_sync.sql",
	"091_rustdesk_oidc.sql",
	"092_service_desk_closed_at.sql",
	"093_remote_consent.sql",
	"094_backup_control.sql",
	"095_backup_rmm_lock.sql",
	"096_backup_control_plan.sql",
	"097_backup_control_admin.sql",
	"098_backup_control_notify.sql",
	"099_backup_control_approval.sql",
	"100_backup_control_database.sql",
	"101_documentation_audience.sql",
	"102_service_attachments.sql",
	"103_service_attachment_s3.sql",
	"104_service_ticket_plus.sql",
	"105_ai_provider_hetzner.sql",
	"106_device_messages.sql",
	"107_ticket_ai.sql",
	"108_documentation_video.sql",
	"109_device_message_permission.sql",
	"110_ids_allowlist.sql",
	"111_dns_filter.sql",
	"112_siem_ai_ticket.sql",
	"113_portal_floorplans.sql",
	"114_portal_users.sql",
	"115_avatars.sql",
	"116_portal_photo_source.sql",
	"117_floorplan_panels.sql",
	"118_agent_tags.sql",
	"119_portal_device_power.sql",
	"120_toner_report.sql",
	"121_portal_power_lock.sql",
	"122_asset_notes.sql",
	"123_asset_credentials.sql",
	"124_portal_tags.sql",
	"125_report_mails_presence.sql",
	"126_floorplan_symbol_scale.sql",
	"127_floorplan_meters_per_unit.sql",
	"128_alerts_open_index.sql",
	"129_history_log_indexes.sql",
	"130_drop_mesh_sync.sql",
	"131_backup_profile_follows_site.sql",
	"135_installer_tokens.sql",
	"136_service_mail_sender_verification.sql",
	"137_wazuh.sql",
	"139_firewall_config.sql",
	"141_agent_sensors.sql",
	"142_sensor_rules_probes.sql",
	"143_ai_skills.sql",
	"144_service_portal_attachments.sql",
	"150_agent_token_hashes.sql",
	"151_sealed_secrets.sql",
	"152_totp_last_counter.sql",
	"153_ticket_collaboration.sql",
	"154_team_integration.sql",
}

const baselineTables = "accounts_user agents_agent agents_agenthistory agents_note agents_pushtoken alerts_alert alerts_matrixdelivery autotasks_automatedtask qdt_inventory_asset qdt_snmp_snmpdevice go_script_note_completion qdt_matrix_delivery_queue qdt_task_dispatch"

// Check identity/state columns before IF NOT EXISTS can hide incompatible DDL.
// Constraints, indexes and defaults still require review after manual changes.
var existingColumns = [][2]string{
	{"go_service_device_session", "digest:varchar agent_id:int8 user_id:int8 site_id:int8 client_id:int8 agent_token_digest:varchar expires_at:timestamptz"},
	{"qdt_patch_run", "id:varchar agent_id:int8 state:varchar fingerprint:varchar plan:jsonb report:jsonb agent_sequence:int8 created_at:timestamptz expires_at:timestamptz updated_at:timestamptz approved_at:timestamptz approved_by:text license_accepted:bool contact_error:text"},
	{"go_inventory_floorplan", "id:int8 site_id:int4 name:varchar building:varchar width:float8 height:float8 rooms:jsonb version:int8 updated_at:timestamptz"},
	{"go_inventory_placement", "asset_id:int8 plan_id:int8 room_id:varchar x:float8 y:float8"},
	{"qdt_email_delivery_queue", "alert_id:int4 recovery:bool state:text created_at:timestamptz expires_at:timestamptz attempted_at:timestamptz completed_at:timestamptz last_error:text"},
	{"qdt_inventory_digest_claim", "asset_id:int8 kind:text due_date:date batch_id:uuid state:text attempted_at:timestamptz completed_at:timestamptz"},
	{"qdt_push_delivery_queue", "id:int8 alert_id:int8 token_id:int8 user_id:int8 site_id:int8 state:text attempts:int4 created_at:timestamptz expires_at:timestamptz next_attempt_at:timestamptz attempted_at:timestamptz completed_at:timestamptz last_error:text"},
	{"qdt_windows_task_sync_claim", "agent_id:int4 task_id:int8 claimed_at:timestamptz"},
	{"qdt_scheduled_task_claim", "agent_id:int4 task_id:int8 occurrence:varchar claimed_at:timestamptz state:text finished_at:timestamptz"},
	{"qdt_snmp_alert_context", "alert_id:int4 device_id:int8 site_id:int8"},
	{"qdt_mdm_device", "id:int8 site_id:int4 platform:text name:varchar serial_number:varchar model_name:varchar assigned_to:varchar state:text version:int8 created_at:timestamptz updated_at:timestamptz"},
	{"qdt_mdm_event", "id:int8 site_id:int4 device_id:int8 actor:varchar action:text before_value:jsonb after_value:jsonb created_at:timestamptz"},
	{"qdt_winupdate_reboot", "agent_id:int4 boot_time:float8 generation:int8 state:text claimed_at:timestamptz finished_at:timestamptz"},
	{"qdt_script_email_delivery", "history_id:int8 recipients:jsonb state:text created_at:timestamptz expires_at:timestamptz attempted_at:timestamptz completed_at:timestamptz"},
	{"qdt_mdm_android_connection", "client_id:int4 enterprise_name:text policy_name:text verified_at:timestamptz created_by:varchar"},
	{"qdt_legacy_report_delivery", "schedule_id:int8 occurrence:timestamptz state:text history_id:int8 completed_at:timestamptz last_error:text"},
	{"qdt_legacy_report_artifact", "history_id:int8 client_id:int8 site_ids:jsonb pdf:bytea"},
	{"qdt_sms_delivery_queue", "alert_id:int4 recovery:bool state:text created_at:timestamptz expires_at:timestamptz attempted_at:timestamptz completed_at:timestamptz last_error:text"},
	{"qdt_alert_action_queue", "alert_id:int4 recovery:bool state:text created_at:timestamptz claimed_at:timestamptz completed_at:timestamptz last_error:text"},
	{"go_policy_sync", "id:int2 generation:int8 completed_generation:int8"},
	{"qdt_agent_recovery_queue", "id:int8 agent_id:int8 mode:text state:text created_at:timestamptz expires_at:timestamptz attempted_at:timestamptz completed_at:timestamptz last_error:text"},
	{"go_agent_removal", "id:int8 agent_pk:int8 agent_id:text hostname:text platform:text mesh_node_id:text requested_by:text stage:text requested_at:timestamptz updated_at:timestamptz"},
	{"agents_agent", "remote_control:jsonb usb_snapshot:jsonb"},
	{"go_usb_event", "id:int8 agent_id:int8 action:text instance_id:text name:text vendor_id:text product_id:text serial:text port_key:text class:text manufacturer:text storage:bool allowed:bool error_msg:text created_at:timestamptz alert_id:int4"},
}

func main() { os.Exit(run(os.Args[1:], os.Stdout)) }

func run(args []string, out io.Writer) int {
	flags := flag.NewFlagSet("upgrade-database", flag.ContinueOnError)
	flags.SetOutput(out)
	apply := flags.Bool("apply", false, "apply atomically to the running local Compose database")
	root := flags.String("root", ".", "repository root containing compose.yaml and api/go/migrations")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(out, "Unexpected arguments.")
		return 2
	}
	fmt.Fprintln(out, "Local Compose upgrade candidates (existing tables are retained):")
	for _, name := range migrations {
		fmt.Fprintln(out, "  "+name)
	}
	fmt.Fprintln(out, "  999-grants.sql\nTarget: Compose service db, local socket, database qdt_rmm.\nBaseline 000/001/002/004/005 required; 000 is never replayed.\nOne transaction, advisory lock, 5-second lock timeout; no data backfill or job execution.\nExisting column types are checked; altered constraints/indexes/defaults require separate review.")
	if !*apply {
		fmt.Fprintln(out, "Preview only: no database connection. Use --apply to execute.")
		return 0
	}
	repo, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintln(out, "Cannot resolve repository root.")
		return 1
	}
	sql, err := buildUpgradeSQL(repo)
	if err != nil {
		fmt.Fprintln(out, "Cannot read upgrade files. Check --root and the migration files.")
		return 1
	}
	host, err := localDockerHost()
	if err != nil {
		fmt.Fprintln(out, "Upgrade refused: cannot confirm a local Docker Unix socket. Remote Docker endpoints are not allowed.")
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), 180*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", composeArgs(repo, host)...)
	cmd.Dir, cmd.Env, cmd.Stdin = repo, dockerEnvironment(), strings.NewReader(sql)
	// Discard subprocess output: errors may include configuration or SQL secrets.
	if err := cmd.Run(); err != nil {
		fmt.Fprintln(out, "Upgrade failed or completion could not be confirmed. Inspect the local database before retrying. Check baseline, schema drift, role and container availability.")
		return 1
	}
	fmt.Fprintln(out, "Local database upgrade committed. Existing data was retained; no jobs were started.")
	return 0
}

func buildUpgradeSQL(root string) (string, error) {
	var columns []string
	for _, table := range existingColumns {
		for _, spec := range strings.Fields(table[1]) {
			column, kind, _ := strings.Cut(spec, ":")
			columns = append(columns, fmt.Sprintf("('%s', '%s', '%s')", table[0], column, kind))
		}
	}
	var sql strings.Builder
	fmt.Fprintf(&sql, `SET LOCAL search_path = public;
SET LOCAL lock_timeout = '5s';
SET LOCAL statement_timeout = '2min';
SELECT pg_advisory_xact_lock(1363432533, 11);
DO $upgrade_guard$
DECLARE item text; expected record; target regclass;
BEGIN
    FOREACH item IN ARRAY ARRAY['%s'] LOOP
        target := to_regclass('public.' || item);
        IF target IS NULL OR NOT EXISTS (
            SELECT 1 FROM pg_class WHERE oid=target AND relkind='r'
        ) THEN
            RAISE EXCEPTION 'Missing local Compose baseline table: %%', item;
        END IF;
    END LOOP;
    FOR expected IN SELECT * FROM (VALUES
            %s
    ) AS columns(table_name, column_name, type_name) LOOP
        target := to_regclass('public.' || expected.table_name);
        IF target IS NOT NULL AND NOT EXISTS (
            SELECT 1 FROM pg_attribute a JOIN pg_type t ON t.oid=a.atttypid
            JOIN pg_class c ON c.oid=a.attrelid
            WHERE a.attrelid=target AND a.attname=expected.column_name
                AND NOT a.attisdropped AND c.relkind='r'
                AND t.typnamespace='pg_catalog'::regnamespace
                AND t.typname=expected.type_name
        ) THEN
            RAISE EXCEPTION 'Existing migration table has incompatible column: %%.%%',
                expected.table_name, expected.column_name;
        END IF;
    END LOOP;
END
$upgrade_guard$;
`, strings.Join(strings.Fields(baselineTables), "', '"), strings.Join(columns, ",\n            "))
	for _, name := range migrations {
		data, err := os.ReadFile(filepath.Join(root, "api/go/migrations", name))
		if err != nil {
			return "", err
		}
		body := strings.TrimSpace(string(data))
		if name == "028_hardware_checks.sql" {
			// This migration also runs standalone during fresh DB initialization.
			// Its outer COMMIT must not end psql's shared upgrade transaction.
			var begin, commit bool
			body, begin = strings.CutPrefix(body, "BEGIN;")
			body, commit = strings.CutSuffix(body, "COMMIT;")
			if !begin || !commit {
				return "", errors.New("unexpected hardware migration transaction wrapper")
			}
		}
		fmt.Fprintf(&sql, "\n-- %s\n%s\n", name, body)
	}
	grants, err := os.ReadFile(filepath.Join(root, "docker/qdt-rmm/999-grants.sql"))
	if err != nil {
		return "", err
	}
	fmt.Fprintf(&sql, "\n-- 999-grants.sql\n%s\n", grants)
	return sql.String(), nil
}

func localDockerHost() (string, error) {
	contextName := strings.TrimSpace(os.Getenv("DOCKER_CONTEXT"))
	host := strings.TrimSpace(os.Getenv("DOCKER_HOST"))
	if contextName != "" || host == "" {
		args := []string{"context", "inspect"}
		if contextName != "" {
			args = append(args, contextName)
		}
		args = append(args, "--format", "{{.Endpoints.docker.Host}}")
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		output, err := exec.CommandContext(ctx, "docker", args...).Output()
		if err != nil {
			return "", errors.New("cannot resolve Docker endpoint")
		}
		host = strings.TrimSpace(string(output))
	}
	if !strings.HasPrefix(host, "unix:///") || strings.ContainsAny(host, "\n\r\x00") {
		return "", errors.New("only a local Docker Unix socket is allowed")
	}
	return host, nil
}

func dockerEnvironment() []string {
	var env []string
	for _, entry := range os.Environ() {
		if !strings.HasPrefix(entry, "DOCKER_HOST=") && !strings.HasPrefix(entry, "DOCKER_CONTEXT=") {
			env = append(env, entry)
		}
	}
	return env
}

func composeArgs(root, host string) []string {
	return []string{"--host", host, "compose", "--project-name", "qdt-rmm", "-f", filepath.Join(root, "compose.yaml"), "exec", "-T", "db", "sh", "-c",
		`test "$POSTGRES_DB" = qdt_rmm || exit 64; exec psql -X --set ON_ERROR_STOP=1 --single-transaction --host=/var/run/postgresql --username="$POSTGRES_USER" --dbname="$POSTGRES_DB" --file=-`}
}
