package agentbus

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/ugorji/go/codec"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func telemetryMessage(t *testing.T, mode string, value any) *nats.Msg {
	t.Helper()
	var data []byte
	if err := codec.NewEncoderBytes(&data, new(codec.MsgpackHandle)).Encode(value); err != nil {
		t.Fatal(err)
	}
	return &nats.Msg{Subject: "agent-test", Reply: mode, Data: data}
}
func TestTelemetryWireAndValidation(t *testing.T) {
	hello := struct {
		Agentid string `json:"agent_id"`
		Version string `json:"version"`
	}{"agent-test", "2.11.0"}
	updates, err := telemetryUpdates(telemetryMessage(t, "agent-hello", hello))
	if err != nil || updates["version"] != "2.11.0" {
		t.Fatalf("wire: %v %v", updates, err)
	}
	if seen, ok := updates["last_seen"].(time.Time); !ok || time.Since(seen) > time.Second {
		t.Fatal("missing heartbeat")
	}
	info := map[string]any{"agent_id": "agent-test", "hostname": "host", "operating_system": "Linux", "plat": "linux", "logged_in_username": "None", "goarch": "amd64", "total_ram": 15.8, "boot_time": int64(1700000000), "needs_reboot": false}
	updates, err = telemetryUpdates(telemetryMessage(t, "agent-agentinfo", info))
	if err != nil || updates["total_ram"] != int64(16) {
		t.Fatalf("info: %v %v", updates, err)
	}
	if _, ok := updates["last_logged_in_user"]; ok {
		t.Fatal("overwriting last user")
	}
	info["mesh"] = map[string]any{"exists": true, "service_ok": true, "service": "active", "session": "wayland"}
	updates, err = telemetryUpdates(telemetryMessage(t, "agent-agentinfo", info))
	if err != nil {
		t.Fatalf("legacy mesh info must not fail check-in: %v", err)
	}
	if _, ok := updates["mesh_health"]; ok {
		t.Fatal("legacy mesh snapshot must be ignored")
	}
	info["mesh"] = "bad"
	if _, err = telemetryUpdates(telemetryMessage(t, "agent-agentinfo", info)); err != nil {
		t.Fatalf("bad mesh must not fail check-in: %v", err)
	}
	info["mesh"] = map[string]any{"exists": true}
	info["remote_control"] = map[string]any{"mode": "mesh_fallback", "available": true, "transport": "nats", "fallback": "meshcentral", "capabilities": []any{"health", "terminal"}}
	updates, err = telemetryUpdates(telemetryMessage(t, "agent-agentinfo", info))
	if err != nil {
		t.Fatalf("remote control info: %v", err)
	}
	rawRemote, ok := updates["remote_control"].(string)
	if !ok || !strings.Contains(rawRemote, `"mode":"mesh_fallback"`) || !strings.Contains(rawRemote, `"terminal"`) {
		t.Fatalf("remote_control %v", updates["remote_control"])
	}
	// A Linux agent also reports which desktop a session would attach to and
	// what blocks the better backend, so the UI can name the fix.
	info["remote_control"] = map[string]any{
		"mode": "go_agent", "available": true, "transport": "nats",
		"interactive_session": "wayland", "desktop_backend": "x11_private",
		"desktop_issue": "/dev/uinput is not writable: add its user to the group input",
		"capabilities":  []any{"health", "desktop_frames"},
	}
	updates, err = telemetryUpdates(telemetryMessage(t, "agent-agentinfo", info))
	if err != nil {
		t.Fatalf("wayland remote control info: %v", err)
	}
	rawRemote, ok = updates["remote_control"].(string)
	if !ok || !strings.Contains(rawRemote, `"desktop_backend":"x11_private"`) || !strings.Contains(rawRemote, "group input") {
		t.Fatalf("remote_control %v", updates["remote_control"])
	}
	info["remote_control"] = map[string]any{"available": true}
	updates, err = telemetryUpdates(telemetryMessage(t, "agent-agentinfo", info))
	if err != nil {
		t.Fatalf("bad remote control must not fail check-in: %v", err)
	}
	if _, ok := updates["remote_control"]; ok {
		t.Fatal("invalid remote_control should be ignored")
	}
	for _, tc := range []struct {
		mode    string
		payload map[string]any
		valid   bool
	}{
		{"agent-disks", map[string]any{"disks": []any{map[string]any{"device": "/", "fstype": "ext4", "total": "100 GB", "used": "20 GB", "free": "80 GB", "percent": 20}}}, true},
		{"agent-winsvc", map[string]any{"services": []any{map[string]any{"name": "sshd", "status": "running"}}}, true},
		{"agent-wmi", map[string]any{"wmi": map[string]any{"cpu": []any{"CPU"}}}, true},
		{"agent-publicip", map[string]any{"public_ip": "2001:db8::1"}, true},
		{"agent-publicip", map[string]any{"public_ip": "bad"}, false},
		{"agent-disks", map[string]any{"disks": "bad"}, false},
		{"agent-hello", map[string]any{"version": 4}, false},
		{"agent-wmi", map[string]any{"wmi": []any{}}, false},
	} {
		tc.payload["agent_id"] = "agent-test"
		_, err := telemetryUpdates(telemetryMessage(t, tc.mode, tc.payload))
		if (err == nil) != tc.valid {
			t.Fatalf("%s valid=%v: %v", tc.mode, tc.valid, err)
		}
	}
	msg := telemetryMessage(t, "agent-hello", hello)
	msg.Subject = "other"
	if _, err := telemetryUpdates(msg); err == nil {
		t.Fatal("mismatch accepted")
	}
	msg.Subject = "agent-test"
	msg.Data = append(msg.Data, 0)
	if _, err := telemetryUpdates(msg); err == nil {
		t.Fatal("trailing bytes accepted")
	}
	msg.Data = make([]byte, maxReplyBytes+1)
	if _, err := telemetryUpdates(msg); err == nil {
		t.Fatal("oversize accepted")
	}
	msg.Reply = "_INBOX.rpc"
	if updates, err := telemetryUpdates(msg); updates != nil || err != nil {
		t.Fatal("RPC parsed")
	}
	info["total_ram"] = -1
	if _, err := telemetryUpdates(telemetryMessage(t, "agent-agentinfo", info)); err == nil {
		t.Fatal("negative RAM accepted")
	}
}
func TestTelemetryPostgres(t *testing.T) {
	if os.Getenv("TRMM_TELEMETRY_TEST_POSTGRES") != "1" {
		t.Skip("set TRMM_TELEMETRY_TEST_POSTGRES=1 for disposable local PostgreSQL")
	}
	db, err := gorm.Open(postgres.Open("postgresql://postgres:trmm-test-only@127.0.0.1:55439/trmm_go_test"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	tx := db.Begin()
	if tx.Error != nil {
		t.Fatal(tx.Error)
	}
	defer tx.Rollback()
	for _, q := range []string{
		`CREATE TEMP TABLE agents_agent(id int,agent_id text,version text,last_seen timestamptz,disks jsonb,remote_control jsonb) ON COMMIT DROP`,
		`CREATE TEMP TABLE accounts_user(id int,agent_id int,username text,is_active bool,is_superuser bool,is_staff bool,is_installer_user bool) ON COMMIT DROP`,
		`CREATE TEMP TABLE authtoken_token(user_id int,key text) ON COMMIT DROP`,
		`INSERT INTO agents_agent(id,agent_id,version,last_seen,disks) VALUES(1,'agent-test','old',NULL,NULL),(2,'disabled','old',NULL,NULL),(3,'unregistered','old',NULL,NULL)`,
		`INSERT INTO accounts_user VALUES(1,1,'agent-test',true,false,false,false),(2,2,'disabled',false,false,false,false)`,
		`INSERT INTO authtoken_token VALUES(1,'test-token'),(2,'test-token-2')`,
	} {
		if err := tx.Exec(q).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"agent-test", "disabled", "unregistered"} {
		if err := storeTelemetry(context.Background(), tx, id, map[string]any{"version": "new", "last_seen": time.Now(), "disks": `[{"device":"/"}]`}); err != nil {
			t.Fatal(err)
		}
	}
	var versions []string
	if err := tx.Table("agents_agent").Order("id").Pluck("version", &versions).Error; err != nil {
		t.Fatal(err)
	}
	if len(versions) != 3 || versions[0] != "new" || versions[1] != "old" || versions[2] != "old" {
		t.Fatalf("authorization: %v", versions)
	}
	if err := tx.Exec(`DELETE FROM authtoken_token WHERE user_id=1`).Error; err != nil {
		t.Fatal(err)
	}
	if err := storeTelemetry(context.Background(), tx, "agent-test", map[string]any{"version": "revoked"}); err != nil {
		t.Fatal(err)
	}
	var version string
	if err := tx.Table("agents_agent").Select("version").Where("id=1").Scan(&version).Error; err != nil {
		t.Fatal(err)
	}
	if version != "new" {
		t.Fatal("revoked accepted")
	}
	if err := storeTelemetry(context.Background(), tx, "agent-test", map[string]any{"remote_control": `{"mode":"mesh_fallback","available":true}`}); err != nil {
		t.Fatal(err)
	}
	var remoteMode string
	if err := tx.Table("agents_agent").Select("remote_control->>'mode'").Where("id=1").Scan(&remoteMode).Error; err != nil {
		t.Fatal(err)
	}
	if remoteMode != "mesh_fallback" {
		t.Fatalf("remote_control not stored: %q", remoteMode)
	}
}

func TestTelemetrySensorsDecoding(t *testing.T) {
	now := time.Now().UTC()
	valid := map[string]any{"agent_id": "agent-test", "collected_at": now.Format(time.RFC3339),
		"readings": []any{map[string]any{"sensor": "memory", "metric": "used_percent", "value": 42.5, "unit": "%", "state": "ok"}}}
	report, err := telemetrySensors(telemetryMessage(t, "agent-sensors", valid), now)
	if err != nil || len(report.Readings) != 1 || *report.Readings[0].Value != 42.5 {
		t.Fatalf("valid report: %+v %v", report, err)
	}
	// MessagePack time values have no JSON counterpart; agents must send strings.
	withTime := map[string]any{"agent_id": "agent-test", "collected_at": now, "readings": []any{}}
	var data []byte
	if err := codec.NewEncoderBytes(&data, &codec.MsgpackHandle{WriteExt: true}).Encode(withTime); err != nil {
		t.Fatal(err)
	}
	if _, err := telemetrySensors(&nats.Msg{Subject: "agent-test", Reply: "agent-sensors", Data: data}, now); err == nil {
		t.Fatal("msgpack time value accepted")
	}
	other := map[string]any{"agent_id": "agent-other", "collected_at": now.Format(time.RFC3339), "readings": []any{}}
	if _, err := telemetrySensors(telemetryMessage(t, "agent-sensors", other), now); err == nil {
		t.Fatal("report for another agent accepted")
	}
	big := map[string]any{"agent_id": "agent-test", "collected_at": now.Format(time.RFC3339), "readings": []any{},
		"padding": strings.Repeat("x", 300<<10)}
	if _, err := telemetrySensors(telemetryMessage(t, "agent-sensors", big), now); err == nil {
		t.Fatal("oversized report accepted")
	}
	if updates, err := telemetryUpdates(telemetryMessage(t, "agent-sensors", valid)); updates != nil || err != nil {
		t.Fatal("sensor reports must not reach agent column updates")
	}
}

func TestHelloStartsSession(t *testing.T) {
	hellos := map[string]time.Time{}
	t0 := time.Now()
	if !helloStartsSession(hellos, "a", t0) || helloStartsSession(hellos, "a", t0.Add(60*time.Second)) || !helloStartsSession(hellos, "a", t0.Add(5*time.Minute)) {
		t.Fatal("config must be resent on first hello and after a gap only")
	}
}

func TestMarkTelemetryCheckin(t *testing.T) {
	updates := map[string]any{"remote_control": `{"mode":"go_agent"}`}
	markTelemetryCheckin(updates)
	var snapshot map[string]any
	if err := json.Unmarshal([]byte(updates["remote_control"].(string)), &snapshot); err != nil || snapshot["telemetry_checkin"] != true || snapshot["mode"] != "go_agent" {
		t.Fatal(updates, err)
	}
	// Without a remote_control snapshot (hello, disks) nothing changes.
	hello := map[string]any{"version": "2.9.0"}
	markTelemetryCheckin(hello)
	if len(hello) != 1 {
		t.Fatal(hello)
	}
	// An agent cannot claim the marker itself: telemetryRemoteControl drops unknown keys.
	raw, ok := telemetryRemoteControl(map[string]any{"mode": "go_agent", "telemetry_checkin": true})
	if !ok || strings.Contains(raw, "telemetry_checkin") {
		t.Fatal(raw)
	}
}

// A current agent reports more than 16 capabilities; none may be lost, but
// oversized lists and invalid entries are still rejected.
func TestTelemetryRemoteControlCapabilities(t *testing.T) {
	caps := []any{"health", "command", "script", "terminal", "files", "wol_relay", "session_lifecycle", "desktop_frames",
		"desktop_input", "desktop_shortcuts", "clipboard_text", "tcp_tunnel_v1", "vnc_tunnel", "remote_preflight",
		"desktop_modes_v1", "file_upload_retry", "file_browse_pagination", "file_upload_resume", "file_download_version",
		"remote_consent", "systemd_services", "telemetry_checkin_subject", "replace_content",
		strings.Repeat("x", 65), "", "bad\x00", 7}
	raw, ok := telemetryRemoteControl(map[string]any{"mode": "go_agent", "capabilities": caps})
	var snapshot struct {
		Capabilities []string `json:"capabilities"`
	}
	if !ok || json.Unmarshal([]byte(raw), &snapshot) != nil || len(snapshot.Capabilities) != 23 ||
		snapshot.Capabilities[22] != "replace_content" || !strings.Contains(raw, "systemd_services") {
		t.Fatal(raw)
	}
	tooMany := make([]any, maxRemoteCapabilities+1)
	for i := range tooMany {
		tooMany[i] = "cap"
	}
	raw, ok = telemetryRemoteControl(map[string]any{"mode": "go_agent", "capabilities": tooMany})
	if !ok || strings.Contains(raw, "capabilities") {
		t.Fatal(raw)
	}
}
