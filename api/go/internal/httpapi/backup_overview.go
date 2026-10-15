package httpapi

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Keep warning classification identical for the latest run and daily totals.
const backupHealthSQL = `CASE
 WHEN r.status='failed' THEN 'failed'
 WHEN r.status IN ('queued','running') THEN 'active'
 WHEN r.status='canceled' THEN 'warning'
 WHEN r.status='success' AND (COALESCE(r.error,'')<>'' OR COALESCE(cp.status,'')='failed'
   OR COALESCE(cp.error,'')<>'' OR r.hook_results @> '[{"status":"failed"}]'::jsonb
   OR COALESCE(r.log_tail,'') ~ '^[0-9]+ Pfade übersprungen') THEN 'warning'
 WHEN r.status='success' THEN 'success' ELSE 'warning' END`

type backupOverviewDay struct {
	ProfileID int64  `json:"-"`
	Day       string `json:"day"`
	Success   int64  `json:"success"`
	Warning   int64  `json:"warning"`
	Failed    int64  `json:"failed"`
	Active    int64  `json:"active"`
}
type backupOverviewRun struct {
	VerificationStatus string     `json:"verification_status"`
	VerificationAt     *time.Time `json:"verification_at"`
	ProfileID          int64      `json:"-"`
	ID                 int64      `json:"id"`
	Status             string     `json:"status"`
	Health             string     `json:"health"`
	CreatedAt          time.Time  `json:"created_at"`
	FinishedAt         *time.Time `json:"finished_at"`
	Error              string     `json:"error"`
	LogTail            string     `json:"log_tail"`
	ReplicaError       string     `json:"replica_error"`
}
type backupOverviewProfile struct {
	UpdatedAt     time.Time           `json:"-"`
	LastScheduled *time.Time          `json:"-"`
	RecoveryReady bool                `json:"recovery_ready"`
	OverdueAt     *time.Time          `json:"overdue_at" gorm:"-"`
	ScheduleError string              `json:"schedule_error" gorm:"-"`
	ID            int64               `json:"id"`
	Name          string              `json:"name"`
	Client        string              `json:"client"`
	Site          string              `json:"site"`
	Agent         string              `json:"agent"`
	Enabled       bool                `json:"enabled"`
	Schedule      string              `json:"schedule"`
	Latest        *backupOverviewRun  `json:"latest" gorm:"-"`
	Days          []backupOverviewDay `json:"days" gorm:"-"`
}

func (s *Server) backupOverview(c fiber.Ctx) error {
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	from := today.AddDate(0, 0, -13)
	days := make([]string, 14)
	for i := range days {
		days[i] = from.AddDate(0, 0, i).Format("2006-01-02")
	}
	sites := clientSiteScope(s.DB.WithContext(c.Context()).Table("clients_site x"), c, false, false).Select("x.id")
	profiles := []backupOverviewProfile{}
	err := s.DB.WithContext(c.Context()).Table("qdt_backup_profile p").
		Select("p.id,p.name,p.enabled,p.schedule,p.updated_at,(p.recovery_package<>'') AS recovery_ready,(SELECT max(sr.created_at) FROM qdt_backup_run sr WHERE sr.profile_id=p.id AND sr.trigger='scheduled') AS last_scheduled,cl.name AS client,cs.name AS site,COALESCE(a.hostname,p.source_hostname) AS agent").
		Joins("JOIN clients_site cs ON cs.id=p.site_id JOIN clients_client cl ON cl.id=cs.client_id").
		Joins("LEFT JOIN agents_agent a ON a.id=p.agent_id").Where("p.site_id IN (?) AND p.archived_at IS NULL", sites).
		Order("cl.name,cs.name,COALESCE(a.hostname,p.source_hostname),p.name,p.id").Scan(&profiles).Error
	if err != nil {
		return err
	}
	if err := backupOverviewHistory(s.DB.WithContext(c.Context()), profiles, from, today.AddDate(0, 0, 1)); err != nil {
		return err
	}
	for i := range profiles {
		p := &profiles[i]
		p.OverdueAt, err = backupOverdueAt(p.Schedule, p.Enabled, p.UpdatedAt, p.LastScheduled, now)
		if err != nil {
			p.ScheduleError = err.Error()
		}
	}
	return c.JSON(fiber.Map{"profiles": profiles, "days": days, "timezone": "UTC", "updated_at": now})
}

func backupOverviewHistory(db *gorm.DB, profiles []backupOverviewProfile, from, to time.Time) error {
	if len(profiles) == 0 {
		return nil
	}
	ids := make([]int64, len(profiles))
	index := make(map[int64]*backupOverviewProfile, len(profiles))
	for i := range profiles {
		ids[i] = profiles[i].ID
		profiles[i].Days = []backupOverviewDay{}
		index[ids[i]] = &profiles[i]
	}
	var latest []backupOverviewRun
	if err := db.Raw(`SELECT DISTINCT ON (r.profile_id) r.profile_id,r.id,r.status,r.created_at,r.finished_at,r.error,r.log_tail,cp.error AS replica_error,
 (SELECT v.status FROM qdt_backup_restore v WHERE v.run_id=r.id AND v.operation='verify' AND v.source='primary' ORDER BY v.id DESC LIMIT 1) AS verification_status,
 (SELECT v.updated_at FROM qdt_backup_restore v WHERE v.run_id=r.id AND v.operation='verify' AND v.source='primary' ORDER BY v.id DESC LIMIT 1) AS verification_at,`+backupHealthSQL+` AS health
 FROM qdt_backup_run r LEFT JOIN qdt_backup_replica cp ON cp.run_id=r.id
 WHERE r.profile_id IN ? ORDER BY r.profile_id,r.created_at DESC,r.id DESC`, ids).Scan(&latest).Error; err != nil {
		return err
	}
	for i := range latest {
		index[latest[i].ProfileID].Latest = &latest[i]
	}
	var totals []backupOverviewDay
	if err := db.Raw(`SELECT profile_id,day,
 count(*) FILTER(WHERE health='success') AS success,count(*) FILTER(WHERE health='warning') AS warning,
 count(*) FILTER(WHERE health='failed') AS failed,count(*) FILTER(WHERE health='active') AS active
 FROM (SELECT r.profile_id,to_char(r.created_at AT TIME ZONE 'UTC','YYYY-MM-DD') AS day,`+backupHealthSQL+` AS health
 FROM qdt_backup_run r LEFT JOIN qdt_backup_replica cp ON cp.run_id=r.id
 WHERE r.profile_id IN ? AND r.created_at>=? AND r.created_at<?) history
 GROUP BY profile_id,day ORDER BY profile_id,day`, ids, from, to).Scan(&totals).Error; err != nil {
		return err
	}
	for _, day := range totals {
		index[day.ProfileID].Days = append(index[day.ProfileID].Days, day)
	}
	return nil
}
