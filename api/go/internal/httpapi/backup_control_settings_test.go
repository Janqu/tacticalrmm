package httpapi

import (
	"encoding/json"
	"encoding/pem"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Janqu/qdt-rmm-go/internal/accounts"
)

func backupControlSchema() ([]byte, error) {
	var out []byte
	for _, name := range []string{"094_backup_control.sql", "098_backup_control_notify.sql", "099_backup_control_approval.sql"} {
		raw, err := os.ReadFile("../../migrations/" + name)
		if err != nil {
			return nil, err
		}
		out = append(out, raw...)
	}
	return out, nil
}

func TestBackupSettingsPostgres(t *testing.T) {
	f := newBackupPlanFixture(t)
	f.app.Get("/settings/", backupControlReadPermission, f.s.backupSettingsGet)
	f.app.Put("/settings/", f.s.auditBackupControl("settings"), f.s.backupSettingsPut)
	var out backupSettingsAnswer
	get := func(path string) backupSettingsAnswer {
		t.Helper()
		out = backupSettingsAnswer{}
		if err := json.Unmarshal([]byte(f.call("GET", path, "", 200)), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if v := get("/settings/"); v.Version != 0 || v.Plan.Time != "22:00" || v.Inherited["plan.time"] != "builtin" || v.Plan.Options.Compression != "normal" {
		t.Fatalf("%+v", v)
	}
	// Scoped: may read the client of a visible site, change neither it nor the global ones.
	get("/settings/?client=1")
	f.call("GET", "/settings/?client=2", "", 404)
	f.call("PUT", "/settings/?client=1", `{"version":0}`, 404)
	f.call("PUT", "/settings/", `{"version":0}`, 403)
	f.p = &accounts.Principal{User: accounts.User{ID: 10, Username: "chef"}, Role: &accounts.Role{ID: 8, CanListSites: true, CanManageSites: true, CanEditCoreSettings: true}}
	f.call("PUT", "/settings/?client=99", `{"version":0}`, 404)
	for _, bad := range []string{`"plan":{"time":"25:00"}`, `"x":1`, `"plan":{"x":1}`, `"upload_mbit":-1`, `"plan":{"time":null}`, `"window":{"from":"1","to":"2","timezone":"UTC"}`, `"plan":{"weekdays":[1,1]}`, `"plan":{"weekdays":[8]}`, `"plan":{"options":{"lvm_snapshot":"auto"}}`, `"plan":[]`} {
		f.call("PUT", "/settings/", `{`+bad+`,"version":0}`, 400)
	}
	f.call("PUT", "/settings/", `{"upload_mbit":50,"window":{"from":"20:00","to":"06:00","timezone":"Europe/Berlin"},"plan":{"time":"21:00"},"version":0}`, 200)
	if body := f.call("PUT", "/settings/", `{"plan":{},"version":0}`, 409); !strings.Contains(body, `"code":"version_conflict"`) {
		t.Fatal(body)
	}
	f.call("PUT", "/settings/?client=1", `{"upload_mbit":5,"window":null,"plan":{},"version":0}`, 200)
	if v := get("/settings/?client=1"); v.UploadMbit != 5 || v.Window != nil || v.Plan.Time != "21:00" || v.Inherited["plan.time"] != "global" || v.Inherited["plan.vss"] != "builtin" || v.Inherited["upload_mbit"] != "" || v.Inherited["window"] != "" || v.Version != 1 {
		t.Fatalf("%+v", v)
	}
	if v := get("/settings/?client=2"); v.UploadMbit != 50 || v.Window == nil || v.Inherited["window"] != "global" {
		t.Fatalf("%+v", v)
	}
	// Plans take over the limits, and their own values win.
	defaults, err := backupSiteSettings(f.db, 1)
	if err != nil || defaults.UploadMbit != 5 {
		t.Fatal(defaults, err)
	}
	zero := 0
	if o := (*backupControlOptions)(nil).resolve(defaults); o == nil || *o.UploadMbit != 5 || o.Window != nil {
		t.Fatal(o)
	}
	if o := (&backupControlOptions{UploadMbit: &zero}).resolve(defaults); *o.UploadMbit != 0 {
		t.Fatal(o)
	}
	if o := (*backupControlOptions)(nil).resolve(backupControlSettings{}); o != nil {
		t.Fatal("older controllers would refuse this", o)
	}
	plan := f.create(strings.Replace(backupPlanFiles, `"upload_concurrency":2`, `"upload_concurrency":2,"options":{"validate_after":true}`, 1))
	f.call("PUT", plan+"members/agent-1/", "", 204)
	f.answer("agent-1", map[string]any{"backup_control": map[string]any{"configured": true}, "backup_key_status": map[string]any{}})
	f.apply(plan, "agent-1", "key_required")
	if o := f.control.profiles[0].Options; o == nil || *o.UploadMbit != 5 || !o.ValidateAfter {
		t.Fatal(o)
	}
	f.apply(plan, "agent-1", "key_required")
	if raw, _ := json.Marshal((*backupControlOptions)(nil).full()); string(raw) != `{"alert_no_success_days":0,"validate_after":false,"includes":[],"on_error":{"skip_unreadable":true,"retries":0,"retry_seconds":30},"compression":"normal","parallel":0,"upload_mbit":0,"window":null,"start":{"random_delay_minutes":0,"require_ac_power":false},"rerun":{"count":0,"minutes":30}}` {
		t.Fatal(string(raw))
	}
	if f.control.updates != 0 {
		t.Fatal("unchanged profile written")
	}
	// What an old agent would silently ignore is refused before it is saved.
	f.call("PUT", plan, `{"name":"Standard","version":1,"settings":`+strings.Replace(backupPlanFiles, `"upload_concurrency":2`, `"upload_concurrency":2,"options":{"includes":["*.doc"]}`, 1)+`}`, 200)
	f.apply(plan, "agent-1", "agent_outdated")
	f.call("PUT", plan, `{"name":"Standard","version":2,"settings":`+strings.Replace(backupPlanFiles, `"upload_concurrency":2`, `"upload_concurrency":2,"options":{"lvm_snapshot":"auto"}`, 1)+`}`, 400)
}

// setBackupTestUpstream points a site at a fake controller with the tenant "t".
func setBackupTestUpstream(t *testing.T, s *Server, site int64, upstream *httptest.Server) {
	t.Helper()
	row := backupControlConnection{SiteID: site, Name: "n", BaseURL: upstream.URL, Tenant: "t", Enabled: true, Version: 1, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw}))}
	var err error
	if row.TokenCipher, err = s.backupControlEncrypt(row, "site-token"); err != nil {
		t.Fatal(err)
	}
	if err = s.DB.Exec("DELETE FROM qdt_backup_control_connection WHERE site_id=?", site).Error; err != nil {
		t.Fatal(err)
	}
	if err = s.DB.Table("qdt_backup_control_connection").Create(&row).Error; err != nil {
		t.Fatal(err)
	}
}
