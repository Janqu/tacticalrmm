package httpapi

import (
	"testing"
	"time"
)

func backupReportNow() time.Time {
	return time.Date(2026, 10, 15, 12, 0, 0, 0, time.UTC)
}

func TestBackupReportStatus(t *testing.T) {
	now := backupReportNow()
	hour := func(h int) *time.Time {
		at := now.Add(-time.Duration(h) * time.Hour)
		return &at
	}
	for _, tc := range []struct {
		name              string
		profile           backupReportProfile
		status            string
		violated, overdue bool
	}{
		{"fresh success", backupReportProfile{Enabled: true, LastSuccessAt: hour(2), LastStatus: "success"}, "Aktuell", false, false},
		{"beyond objective", backupReportProfile{Enabled: true, LastSuccessAt: hour(30), LastStatus: "success"}, "RPO verletzt", true, false},
		{"never succeeded", backupReportProfile{Enabled: true, LastStatus: "failed"}, "Ohne erfolgreichen Lauf", true, false},
		{"never ran", backupReportProfile{Enabled: true}, "Noch kein Lauf", true, false},
		{"disabled is not a violation but no protection either", backupReportProfile{LastSuccessAt: hour(2)}, "Deaktiviert", false, false},
		{"success with warning stays visible", backupReportProfile{Enabled: true, LastSuccessAt: hour(1), LastSuccessHealth: "warning"}, "Erfolg mit Warnung", false, false},
		{"recovery point holds after a later failure", backupReportProfile{Enabled: true, LastSuccessAt: hour(1), LastStatus: "failed"}, "Aktuell, letzter Lauf fehlerhaft", false, false},
		{"an unparsable schedule never runs", backupReportProfile{Enabled: true, Schedule: `{"kind":"nope"}`, LastSuccessAt: hour(1)}, "Zeitplan ungültig", true, true},
	} {
		status, violated, overdue := backupReportStatus(tc.profile, 24*time.Hour, now)
		if status != tc.status || violated != tc.violated || overdue != tc.overdue {
			t.Fatalf("%s: got %q violated=%v overdue=%v", tc.name, status, violated, overdue)
		}
	}
}

func TestBackupReportStatusMissedSchedule(t *testing.T) {
	now := backupReportNow()
	success := now.Add(-3 * time.Hour)
	profile := backupReportProfile{
		Enabled:       true,
		Schedule:      `{"kind":"daily","time":"01:00","timezone":"UTC"}`,
		UpdatedAt:     now.AddDate(0, 0, -30),
		LastScheduled: nil,
		LastSuccessAt: &success,
		LastStatus:    "success",
	}
	status, violated, overdue := backupReportStatus(profile, 24*time.Hour, now)
	if status != "Zeitplan verpasst" || violated || !overdue {
		t.Fatalf("missed daily slot: %q violated=%v overdue=%v", status, violated, overdue)
	}
	// A recovery point outside the objective outranks the missed slot.
	stale := now.Add(-40 * time.Hour)
	profile.LastSuccessAt = &stale
	if status, violated, overdue = backupReportStatus(profile, 24*time.Hour, now); status != "RPO verletzt" || !violated || !overdue {
		t.Fatalf("stale and missed: %q violated=%v overdue=%v", status, violated, overdue)
	}
}

func TestAssembleBackupReportTopic(t *testing.T) {
	now := backupReportNow()
	fresh := now.Add(-90 * time.Minute)
	stale := now.Add(-50 * time.Hour)
	verified := now.AddDate(0, 0, -1)
	one, two := int64(1), int64(2)
	agents := []healthReportAgent{
		{ID: 1, AgentID: "a1", Hostname: "SRV01", Site: "Zentrale", SiteID: 7},
		{ID: 2, AgentID: "a2", Hostname: "SRV02", Site: "Zentrale", SiteID: 7},
		{ID: 3, AgentID: "a3", Hostname: "PC03", Site: "Zentrale", SiteID: 7},
	}
	profiles := []backupReportProfile{
		{ProfileID: 10, AgentPK: &one, Name: "Dateien", Site: "Zentrale", Host: "SRV01", Enabled: true,
			LastSuccessAt: &fresh, LastStatus: "success", VerifyStatus: "success", VerifiedAt: &verified},
		{ProfileID: 11, AgentPK: &two, Name: "Datenbank", Site: "Zentrale", Host: "SRV02", Enabled: true,
			LastSuccessAt: &stale, LastStatus: "failed", Failures: 3},
		{ProfileID: 12, AgentPK: nil, Name: "NAS", Site: "Zentrale", Host: "nas-alt", Enabled: false},
	}
	topic := assembleBackupReportTopic(agents, profiles, 24, now)

	metrics := map[string]int64{}
	for _, metric := range topic.Metrics {
		metrics[metric.Key] = metric.Value
	}
	for key, want := range map[string]int64{
		"total_agents": 3, "backup_protected": 2, "backup_without_profile": 1,
		"backup_rpo_violations": 1, "backup_overdue": 0, "backup_failed_runs": 3,
		"backup_unverified": 1, "backup_disabled_profiles": 1,
	} {
		if metrics[key] != want {
			t.Fatalf("metric %s = %d, want %d", key, metrics[key], want)
		}
	}
	if len(topic.Rows) != 4 {
		t.Fatalf("rows %d, want one per profile plus the unprotected device", len(topic.Rows))
	}
	// The device without an enabled profile is listed last and named as such.
	last := topic.Rows[3]
	if last[0] != "PC03" || last[3] != "Kein aktives Profil" {
		t.Fatalf("unprotected row %#v", last)
	}
	if age, ok := topic.Rows[0][5].(float64); !ok || age != 1.5 {
		t.Fatalf("age %#v, want 1.5 hours", topic.Rows[0][5])
	}
	if topic.Rows[0][6] != "Geprüft · 2026-10-14" {
		t.Fatalf("verification %#v", topic.Rows[0][6])
	}
	if topic.Rows[1][3] != "RPO verletzt" || topic.Rows[2][3] != "Deaktiviert" {
		t.Fatalf("status column %#v / %#v", topic.Rows[1][3], topic.Rows[2][3])
	}
	if topic.Rows[2][4] != "–" || topic.Rows[2][5] != "–" {
		t.Fatalf("profile without success must not claim a recovery point: %#v", topic.Rows[2])
	}
	severities := map[string]string{}
	for _, action := range topic.Actions {
		severities[action["title"].(string)] = action["severity"].(string)
	}
	if severities["Wiederherstellungspunkt überschritten"] != "negative" {
		t.Fatalf("actions %#v", topic.Actions)
	}
	if _, ok := severities["Verpasste Zeitpläne"]; ok {
		t.Fatal("no profile missed a schedule, so no recommendation may appear")
	}
	if len(topic.Notes) < 4 {
		t.Fatalf("notes %#v", topic.Notes)
	}
}

func TestAssembleBackupReportTopicWithoutProfiles(t *testing.T) {
	now := backupReportNow()
	topic := assembleBackupReportTopic([]healthReportAgent{{ID: 1, Hostname: "SRV01", Site: "Zentrale", SiteID: 7}}, nil, 24, now)
	if len(topic.Rows) != 1 || topic.Rows[0][3] != "Kein aktives Profil" {
		t.Fatalf("rows %#v", topic.Rows)
	}
	if topic.EmptyMessage == "" || len(topic.Actions) == 0 {
		t.Fatal("an unprotected estate must still produce guidance")
	}
}
