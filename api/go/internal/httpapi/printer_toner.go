package httpapi

import (
	"encoding/json"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/audit"
	"github.com/gofiber/fiber/v3"
	"gorm.io/gorm"
)

// Toner levels and consumption of SNMP printers for floor plans, the customer
// portal and the weekly toner report.

// tonerRiseThreshold: a level jump of at least 10 percentage points counts as a
// cartridge change or refill; smaller rises are measurement noise.
const tonerRiseThreshold = 10

var tonerZone, _ = time.LoadLocation("Europe/Berlin")

type tonerDay struct {
	Day     string  `json:"day"`
	Percent float64 `json:"percent"`
}

// supplyUsage accumulates one supply's valid readings in time order.
type supplyUsage struct {
	Consumption float64    // percentage points used
	Changes     int        // rises >= tonerRiseThreshold
	Daily       []tonerDay // last value per Berlin day
	last        *float64
}

func (u *supplyUsage) add(value float64, at time.Time) {
	if u.last != nil {
		switch delta := value - *u.last; {
		case delta >= tonerRiseThreshold:
			u.Changes++
		case delta < 0:
			u.Consumption -= delta
		default:
			// A small rise is noise: it takes back the drop it follows.
			u.Consumption = max(0, u.Consumption-delta)
		}
	}
	day := at.In(tonerZone).Format("2006-01-02")
	if n := len(u.Daily); n > 0 && u.Daily[n-1].Day == day {
		u.Daily[n-1].Percent = value
	} else {
		u.Daily = append(u.Daily, tonerDay{day, value})
	}
	u.last = &value
}

// printerUsage summarizes one printer's supply.* and pages.total readings,
// which must arrive in time order. Invalid values are skipped, so consecutive
// valid readings are compared across gaps.
type printerUsage struct {
	Supplies  map[string]*supplyUsage // by metric
	Pages     *float64                // nil without two valid counter readings
	lastPages *float64
}

func (p *printerUsage) add(r printerReading) {
	if r.Value == nil || math.IsNaN(*r.Value) || math.IsInf(*r.Value, 0) || *r.Value < 0 {
		return
	}
	value := *r.Value
	switch {
	case strings.HasPrefix(r.Metric, "supply."):
		if value > 100 {
			return
		}
		if p.Supplies == nil {
			p.Supplies = map[string]*supplyUsage{}
		}
		if p.Supplies[r.Metric] == nil {
			p.Supplies[r.Metric] = &supplyUsage{}
		}
		p.Supplies[r.Metric].add(value, r.Timestamp)
	case r.Metric == "pages.total":
		if p.lastPages != nil {
			if p.Pages == nil {
				p.Pages = new(float64)
			}
			// A drop is a counter reset: that step is skipped, not subtracted.
			if value > *p.lastPages {
				*p.Pages += value - *p.lastPages
			}
		}
		p.lastPages = &value
	}
}

// printerHistory feeds readings per device in time order: raw readings (kept a
// week), hourly last values (kept 90 days) and, older than that, monthly page counters.
func printerHistory(db *gorm.DB, ids []int64, since, until time.Time, each func(printerReading)) error {
	if len(ids) == 0 {
		return nil
	}
	rows, err := db.Raw(`SELECT device_id,metric,value,timestamp FROM (
 SELECT device_id,metric,value,timestamp FROM qdt_snmp_snmpreading WHERE device_id IN @ids AND timestamp>=@since AND timestamp<=@until AND (metric LIKE 'supply.%' OR metric='pages.total')
 UNION ALL SELECT device_id,metric,value,timestamp FROM go_snmp_hourly WHERE device_id IN @ids AND timestamp>=@since AND timestamp<=@until AND (metric LIKE 'supply.%' OR metric='pages.total')
 UNION ALL SELECT device_id,'pages.total',value,timestamp FROM go_snmp_counter_monthly WHERE device_id IN @ids AND timestamp>=@since AND timestamp<@hourly) h
 ORDER BY device_id,timestamp`, map[string]any{"ids": ids, "since": since, "until": until, "hourly": until.AddDate(0, 0, -90)}).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r printerReading
		if err := rows.Scan(&r.DeviceID, &r.Metric, &r.Value, &r.Timestamp); err != nil {
			return err
		}
		each(r)
	}
	return rows.Err()
}

type printerSupply struct {
	Name       string    `json:"name"`
	Percent    float64   `json:"percent"`
	Severity   string    `json:"severity"`
	MeasuredAt time.Time `json:"measured_at"`
}

// latestPrinterSupplies returns the newest valid supply levels per printer with
// the device's threshold severity ("", "warning", "error"). A renamed metric leaves
// its old latest row behind, so rows older than 2 days before the device's newest
// reading are stale and skipped.
func latestPrinterSupplies(db *gorm.DB, ids []int64) (map[int64][]printerSupply, error) {
	out := map[int64][]printerSupply{}
	if len(ids) == 0 {
		return out, nil
	}
	var rows []struct {
		DeviceID   int64
		Metric     string
		Value      *float64
		Timestamp  time.Time
		Thresholds json.RawMessage
	}
	if err := db.Table("go_snmp_latest l").Joins("JOIN qdt_snmp_snmpdevice d ON d.id=l.device_id").
		Where("l.device_id IN ? AND d.device_type='printer' AND l.metric LIKE 'supply.%'", ids).
		Where("l.timestamp >= (SELECT max(m.timestamp) FROM go_snmp_latest m WHERE m.device_id=l.device_id) - interval '2 days'").
		Select("l.device_id,l.metric,l.value,l.timestamp,d.thresholds").Order("l.device_id,l.metric").Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, r := range rows {
		if r.Value == nil || math.IsNaN(*r.Value) || *r.Value < 0 || *r.Value > 100 {
			continue
		}
		out[r.DeviceID] = append(out[r.DeviceID], printerSupply{Name: strings.TrimPrefix(r.Metric, "supply."), Percent: *r.Value, Severity: printerSeverity(r.Thresholds, r.Metric, *r.Value), MeasuredAt: r.Timestamp})
	}
	return out, nil
}

type tonerSupplyView struct {
	printerSupply
	HasLevel    bool       `json:"has_level"`
	Consumption float64    `json:"consumption"`
	Changes     int        `json:"changes"`
	Daily       []tonerDay `json:"daily"`
}

// tonerPrinter is the customer projection of a printer: no IP, no SNMP settings.
type tonerPrinter struct {
	ID       int64             `json:"id"`
	Name     string            `json:"name"`
	SiteName string            `json:"site_name"`
	Model    string            `json:"model"`
	LastSeen *time.Time        `json:"last_seen"`
	Pages    *float64          `json:"pages" gorm:"-"`
	Supplies []tonerSupplyView `json:"supplies" gorm:"-"`
}

// severityRank orders error before warning before ok.
func severityRank(severity string) int {
	switch severity {
	case "error":
		return 0
	case "warning":
		return 1
	}
	return 2
}

func (p tonerPrinter) worst() int {
	rank := 2
	for _, s := range p.Supplies {
		if s.HasLevel {
			rank = min(rank, severityRank(s.Severity))
		}
	}
	return rank
}

// clientTonerPrinters lists every printer in the client's sites with current
// levels and usage since the given time.
func clientTonerPrinters(db *gorm.DB, clientID int64, since, until time.Time) ([]tonerPrinter, error) {
	printers := []tonerPrinter{}
	if err := db.Table("qdt_snmp_snmpdevice d").Joins("JOIN clients_site s ON s.id=d.site_id").
		Where("s.client_id=? AND d.device_type='printer'", clientID).
		Select("d.id,d.name,s.name AS site_name,COALESCE(d.model_name,'') AS model,d.last_seen").Order("s.name,d.name,d.id").Find(&printers).Error; err != nil {
		return nil, err
	}
	ids := make([]int64, len(printers))
	for i, p := range printers {
		ids[i] = p.ID
	}
	latest, err := latestPrinterSupplies(db, ids)
	if err != nil {
		return nil, err
	}
	usage := map[int64]*printerUsage{}
	if err := printerHistory(db, ids, since, until, func(r printerReading) {
		if usage[r.DeviceID] == nil {
			usage[r.DeviceID] = &printerUsage{}
		}
		usage[r.DeviceID].add(r)
	}); err != nil {
		return nil, err
	}
	for i := range printers {
		p := &printers[i]
		u := usage[p.ID]
		if u == nil {
			u = &printerUsage{}
		}
		p.Pages, p.Supplies = u.Pages, []tonerSupplyView{}
		seen := map[string]bool{}
		for _, current := range latest[p.ID] {
			seen["supply."+current.Name] = true
			p.Supplies = append(p.Supplies, tonerSupplyView{printerSupply: current, HasLevel: true})
		}
		for metric := range u.Supplies {
			if !seen[metric] {
				p.Supplies = append(p.Supplies, tonerSupplyView{printerSupply: printerSupply{Name: strings.TrimPrefix(metric, "supply.")}})
			}
		}
		slices.SortFunc(p.Supplies, func(a, b tonerSupplyView) int { return strings.Compare(a.Name, b.Name) })
		for j := range p.Supplies {
			s := &p.Supplies[j]
			s.Daily = []tonerDay{}
			if h := u.Supplies["supply."+s.Name]; h != nil {
				s.Consumption, s.Changes, s.Daily = math.Round(h.Consumption*10)/10, h.Changes, h.Daily
			}
		}
	}
	return printers, nil
}

func (s *Server) registerPortalPrinters(app *fiber.App, base string, writeRate fiber.Handler) {
	app.Get(base+"/printers/", s.portalAuthenticate, portalAdminGuard, s.portalPrinters)
	app.Put(base+"/printers/report/", s.portalAuthenticate, portalAdminGuard, writeRate, s.portalTonerReportSave)
}

func (s *Server) portalPrinters(c fiber.Ctx) error {
	days := map[string]int{"30": 30, "90": 90, "365": 365}[c.Query("days", "90")]
	if days == 0 {
		return fiber.NewError(400, "Zeitraum: 30, 90 oder 365 Tage.")
	}
	contact := portalContact(c)
	now := time.Now().UTC()
	printers, err := clientTonerPrinters(s.DB.WithContext(c.Context()), contact.ClientID, now.AddDate(0, 0, -days), now)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"days": days, "printers": printers, "toner_report": contact.TonerReport, "email": contact.Email})
}

// portalTonerReportSave lets a customer admin opt in or out of the weekly mail for themselves.
func (s *Server) portalTonerReportSave(c fiber.Ctx) error {
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if len(c.Body()) > 256 || json.Unmarshal(c.Body(), &input) != nil || input.Enabled == nil {
		return fiber.NewError(400, "Ungültige Änderung.")
	}
	contact := portalContact(c)
	err := s.DB.WithContext(c.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Table("go_service_contact").Where("id=?", contact.ID).Update("toner_report", *input.Enabled).Error; err != nil {
			return err
		}
		return audit.Write(tx, audit.Entry{Username: contact.Email, ObjectType: "service_desk", Action: "modify", BeforeValue: map[string]any{"toner_report": contact.TonerReport}, AfterValue: map[string]any{"toner_report": *input.Enabled},
			Message: "Customer portal toner report subscription changed", DebugInfo: portalAuditInfo(c, contact)})
	})
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"toner_report": *input.Enabled})
}
