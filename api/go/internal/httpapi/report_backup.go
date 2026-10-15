package httpapi

import (
	"math"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Backup topic: which devices hold a usable recovery point, and which have
// fallen behind the agreed objective. A recovery point is the newest run with
// status success; queued, running and failed runs never count as one.

type backupReportProfile struct {
	ProfileID         int64
	AgentPK           *int64
	Name              string
	Site              string
	Host              string
	Enabled           bool
	Schedule          string
	UpdatedAt         time.Time
	LastScheduled     *time.Time
	LastSuccessAt     *time.Time
	LastSuccessHealth string
	LastStatus        string
	Failures          int64
	VerifyStatus      string
	VerifiedAt        *time.Time
}

func buildBackupReportTopic(db *gorm.DB, _ int64, agents []healthReportAgent, config fiber.Map, now time.Time) (*reportTopic, error) {
	siteIDs := []int64{}
	seen := map[int64]bool{}
	for _, agent := range agents {
		if !seen[agent.SiteID] {
			seen[agent.SiteID] = true
			siteIDs = append(siteIDs, agent.SiteID)
		}
	}
	profiles, err := backupReportProfiles(db, siteIDs, now.AddDate(0, 0, -7))
	if err != nil {
		return nil, err
	}
	hours, _ := config["rpo_hours"].(int64)
	if hours < 1 {
		hours = 24
	}
	return assembleBackupReportTopic(agents, profiles, hours, now), nil
}

func backupReportProfiles(db *gorm.DB, siteIDs []int64, since time.Time) ([]backupReportProfile, error) {
	profiles := []backupReportProfile{}
	if len(siteIDs) == 0 {
		return profiles, nil
	}
	// One row per profile: newest success with its health, newest run of any
	// status, failures in the window, and the verification of that success.
	err := db.Raw(`SELECT p.id AS profile_id,p.agent_id AS agent_pk,p.name,p.enabled,p.schedule,p.updated_at,
 cs.name AS site,COALESCE(a.hostname,p.source_hostname) AS host,
 (SELECT max(sr.created_at) FROM qdt_backup_run sr WHERE sr.profile_id=p.id AND sr.trigger='scheduled') AS last_scheduled,
 ok.success_at AS last_success_at,ok.health AS last_success_health,
 recent.status AS last_status,
 (SELECT count(*) FROM qdt_backup_run fr WHERE fr.profile_id=p.id AND fr.status='failed' AND fr.created_at>=?) AS failures,
 v.status AS verify_status,v.updated_at AS verified_at
 FROM qdt_backup_profile p
 JOIN clients_site cs ON cs.id=p.site_id
 LEFT JOIN agents_agent a ON a.id=p.agent_id
 LEFT JOIN LATERAL (SELECT r.id,COALESCE(r.finished_at,r.created_at) AS success_at,`+backupHealthSQL+` AS health
   FROM qdt_backup_run r LEFT JOIN qdt_backup_replica cp ON cp.run_id=r.id
   WHERE r.profile_id=p.id AND r.status='success' ORDER BY r.created_at DESC,r.id DESC LIMIT 1) ok ON true
 LEFT JOIN LATERAL (SELECT r.status FROM qdt_backup_run r
   WHERE r.profile_id=p.id ORDER BY r.created_at DESC,r.id DESC LIMIT 1) recent ON true
 LEFT JOIN LATERAL (SELECT vr.status,vr.updated_at FROM qdt_backup_restore vr
   WHERE vr.run_id=ok.id AND vr.operation='verify' AND vr.source='primary' ORDER BY vr.id DESC LIMIT 1) v ON true
 WHERE p.site_id IN ? AND p.archived_at IS NULL
 ORDER BY cs.name,COALESCE(a.hostname,p.source_hostname),p.name,p.id`, since, siteIDs).Scan(&profiles).Error
	return profiles, err
}

func assembleBackupReportTopic(agents []healthReportAgent, profiles []backupReportProfile, rpoHours int64, now time.Time) *reportTopic {
	topic := &reportTopic{
		TableTitle:   "Sicherungen und Wiederherstellungspunkte",
		Headers:      []string{"Gerät", "Standort", "Profil", "Status", "Letzter Erfolg", "Alter (Stunden)", "Verifikation"},
		Rows:         [][]any{},
		Metrics:      []reportTopicMetric{{"total_agents", "Geräte im Umfang", int64(len(agents))}},
		Notes:        []string{},
		Actions:      []fiber.Map{},
		EmptyMessage: "Keine Backup-Profile im Umfang. Geräte ohne Profil sind nicht gesichert.",
	}
	rpo := time.Duration(rpoHours) * time.Hour
	protected := map[int64]bool{}
	var violations, overdue, disabled, unverified, failures int64
	for _, profile := range profiles {
		if profile.Enabled && profile.AgentPK != nil {
			protected[*profile.AgentPK] = true
		}
		failures += profile.Failures
		status, violated, missed := backupReportStatus(profile, rpo, now)
		if violated {
			violations++
		}
		if missed {
			overdue++
		}
		if !profile.Enabled {
			disabled++
		}
		if profile.LastSuccessAt != nil && profile.VerifyStatus != "success" {
			unverified++
		}
		success, age := "–", any("–")
		if profile.LastSuccessAt != nil {
			success = profile.LastSuccessAt.UTC().Format("2006-01-02 15:04")
			age = math.Round(now.Sub(*profile.LastSuccessAt).Hours()*10) / 10
		}
		verification := "Nicht geprüft"
		if profile.VerifyStatus != "" {
			verification = backupReportVerification[profile.VerifyStatus]
			if verification == "" {
				verification = profile.VerifyStatus
			}
			if profile.VerifiedAt != nil {
				verification += " · " + profile.VerifiedAt.UTC().Format("2006-01-02")
			}
		}
		host := profile.Host
		if host == "" {
			host = "Unbekanntes Gerät"
		}
		topic.Rows = append(topic.Rows, []any{host, profile.Site, profile.Name, status, success, age, verification})
	}
	// Devices the operator believes are covered but are not: no enabled profile
	// at all. Listed last so the protected profiles read as one block.
	var without int64
	for _, agent := range agents {
		if protected[agent.ID] {
			continue
		}
		without++
		topic.Rows = append(topic.Rows, []any{agent.Hostname, agent.Site, "–", "Kein aktives Profil", "–", "–", "–"})
	}
	metric := func(key, label string, value int64) {
		topic.Metrics = append(topic.Metrics, reportTopicMetric{key, label, value})
	}
	metric("backup_protected", "Geräte mit aktivem Profil", int64(len(protected)))
	metric("backup_without_profile", "Geräte ohne aktives Profil", without)
	metric("backup_rpo_violations", "Profile über dem RPO-Ziel", violations)
	metric("backup_overdue", "Profile mit verpasstem Zeitplan", overdue)
	metric("backup_failed_runs", "Fehlgeschlagene Läufe (7 Tage)", failures)
	metric("backup_unverified", "Sicherungen ohne Integritätsprüfung", unverified)
	metric("backup_disabled_profiles", "Deaktivierte Profile", disabled)
	action := func(count int64, title, text, severity string) {
		if count > 0 {
			topic.Actions = append(topic.Actions, fiber.Map{"count": count, "title": title, "text": text, "severity": severity})
		}
	}
	action(violations, "Wiederherstellungspunkt überschritten",
		"Betroffene Profile sofort prüfen: letzter Erfolg liegt außerhalb des Ziels oder fehlt ganz.", "negative")
	action(without, "Geräte ohne aktives Profil",
		"Sicherungsbedarf klären und entweder ein Profil anlegen oder die Ausnahme dokumentieren.", "warning")
	action(overdue, "Verpasste Zeitpläne",
		"Agent-Erreichbarkeit und Zeitplan prüfen; ein verpasster Start erzeugt keinen neuen Wiederherstellungspunkt.", "warning")
	action(failures, "Fehlgeschlagene Läufe",
		"Fehlertexte der letzten sieben Tage auswerten und Ursache beheben.", "warning")
	action(unverified, "Sicherungen ohne Integritätsprüfung",
		"Vollständige Prüfung einplanen; ungeprüft heißt nicht fehlerhaft, aber unbewiesen.", "warning")
	topic.Notes = append(topic.Notes,
		"Als Wiederherstellungspunkt gilt der jüngste Lauf mit Status Erfolg. Alle Zeitstempel in UTC.",
		"Das Ziel von "+strconv.FormatInt(rpoHours, 10)+" Stunden gilt für jedes Profil im Umfang; abweichende Zusagen je Kunde sind hier nicht abgebildet.",
		"Deaktivierte Profile schützen nicht. Geräte ohne aktives Profil werden getrennt gezählt und am Ende der Tabelle gelistet.",
		"Profile ohne zugeordneten Agenten erscheinen mit ihrem gespeicherten Quellnamen und folgen dem Gerätetyp-Filter nicht.",
		"Die Integritätsprüfung bezieht sich auf den jüngsten erfolgreichen Lauf und beweist Lesbarkeit, nicht Anwendungsstart.")
	return topic
}

var backupReportVerification = map[string]string{
	"queued":   "Prüfung wartet",
	"running":  "Prüfung läuft",
	"success":  "Geprüft",
	"failed":   "Prüfung fehlgeschlagen",
	"canceled": "Prüfung abgebrochen",
}

// backupReportStatus reports the row label, whether the profile misses the
// objective, and whether a scheduled start was missed.
func backupReportStatus(profile backupReportProfile, rpo time.Duration, now time.Time) (string, bool, bool) {
	if !profile.Enabled {
		return "Deaktiviert", false, false
	}
	missed := false
	overdueAt, err := backupOverdueAt(profile.Schedule, profile.Enabled, profile.UpdatedAt, profile.LastScheduled, now)
	if err != nil {
		return "Zeitplan ungültig", true, true
	}
	if overdueAt != nil {
		missed = true
	}
	if profile.LastSuccessAt == nil {
		if profile.LastStatus == "" {
			return "Noch kein Lauf", true, missed
		}
		return "Ohne erfolgreichen Lauf", true, missed
	}
	if now.Sub(*profile.LastSuccessAt) > rpo {
		return "RPO verletzt", true, missed
	}
	if missed {
		return "Zeitplan verpasst", false, true
	}
	if profile.LastSuccessHealth == "warning" {
		return "Erfolg mit Warnung", false, false
	}
	if profile.LastStatus == "failed" {
		return "Aktuell, letzter Lauf fehlerhaft", false, false
	}
	return "Aktuell", false, false
}
