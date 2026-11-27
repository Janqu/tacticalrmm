package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (s *Server) registerSNMPHistory(app *fiber.App) {
	base := "/qdt_snmp/devices/:pk<regex(^[0-9]+$)>/"
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, base+"readings/", s.authenticate, require("can_list_sites"), s.snmpReadings)
	app.Add([]string{fiber.MethodGet, fiber.MethodHead}, base+"counters/", s.authenticate, require("can_list_sites"), s.snmpCounters)
}

func (s *Server) snmpHistoryDevice(c fiber.Ctx) (int64, error) {
	if err := snmpHuman(c); err != nil {
		return 0, err
	}
	id, err := identifier(c)
	if err != nil {
		return 0, err
	}
	if id == 0 {
		return 0, fiber.NewError(404, "No SnmpDevice matches the given query.")
	}
	db := s.DB.WithContext(c.Context())
	row, err := readRow(db, "qdt_snmp_snmpdevice", id, false)
	if err != nil {
		return 0, lookupError(err, "SnmpDevice")
	}
	return id, hasPermOnObject(db, c, true, int64(checkResultInt(row["site_id"])))
}

func snmpHistoryWindow(raw, name string, maximum int64) (int64, string) {
	integer, valid := registryPage(raw)
	if !valid {
		return 0, name + " must be an integer"
	}
	n, err := integer.Int64()
	if err != nil || n < 1 || n > maximum {
		return 0, fmt.Sprintf("%s must be between 1 and %d", name, maximum)
	}
	return n, ""
}

type snmpHistoryReading struct {
	Metric     string    `json:"metric"`
	Value      *float64  `json:"value"`
	Text       *string   `json:"text"`
	Timestamp  time.Time `json:"-"`
	Stamp      *string   `json:"timestamp" gorm:"-"`
	Minimum    *float64  `json:"minimum,omitempty"`
	Maximum    *float64  `json:"maximum,omitempty"`
	Average    *float64  `json:"average,omitempty"`
	Resolution string    `json:"resolution"`
}

func (s *Server) snmpReadings(c fiber.Ctx) error {
	id, err := s.snmpHistoryDevice(c)
	if err != nil {
		return err
	}
	raw, present := lastQuery(c, "days")
	if !present {
		raw = "30"
	}
	days, message := snmpHistoryWindow(raw, "days", 365)
	if message != "" {
		return c.Status(400).JSON(message)
	}
	// Keep value as the last sample: averaging counters would change their meaning.
	query := s.DB.WithContext(c.Context()).Table(`(
 SELECT device_id,metric,value,text,timestamp,NULL::double precision AS minimum,
 NULL::double precision AS maximum,NULL::double precision AS average,'raw' AS resolution FROM qdt_snmp_snmpreading
 UNION ALL SELECT device_id,metric,value,text,timestamp,minimum,maximum,total/NULLIF(samples,0),'hour'
 FROM go_snmp_hourly) AS history`).
		Where("device_id=? AND timestamp>=?", id, time.Now().Add(-time.Duration(days)*24*time.Hour))
	if metric, present := lastQuery(c, "metric"); present {
		query = query.Where("metric=?", metric)
	}
	rows := []snmpHistoryReading{}
	if err := query.Order("timestamp DESC").Find(&rows).Error; err != nil {
		return err
	}
	for i := range rows {
		rows[i].Stamp = datetime(&rows[i].Timestamp)
	}
	return c.JSON(rows)
}

type snmpCounterReading struct {
	Timestamp time.Time
	Value     float64
	Reset     bool
}

type snmpCounterMonth struct {
	Month       string       `json:"month"`
	Counter     float64      `json:"counter"`
	Pages       *json.Number `json:"pages"`
	Reset       bool         `json:"reset"`
	monthNumber int
}

// Rows are chronological and exclude null values. A drop anywhere in a month
// invalidates that month's delta, even if the counter later catches up again.
func snmpCounterMonths(rows []snmpCounterReading, months int) []snmpCounterMonth {
	out := []snmpCounterMonth{}
	previousMonth := 0
	for i, row := range rows {
		stamp := row.Timestamp.UTC()
		month := stamp.Year()*12 + int(stamp.Month())
		reset := row.Reset || i > 0 && row.Value < rows[i-1].Value
		if month == previousMonth && len(out) > 0 {
			last := &out[len(out)-1]
			last.Counter, last.Reset = row.Value, last.Reset || reset
		} else {
			out = append(out, snmpCounterMonth{Month: fmt.Sprintf("%d-%02d", stamp.Year(), stamp.Month()), Counter: row.Value, Reset: reset, monthNumber: month})
		}
		previousMonth = month
	}
	for i := 1; i < len(out); i++ {
		if !out[i].Reset && out[i].monthNumber == out[i-1].monthNumber+1 {
			value := json.Number(strconv.FormatFloat(math.RoundToEven(out[i].Counter-out[i-1].Counter), 'f', 0, 64))
			out[i].Pages = &value
		}
	}
	if len(out) > months {
		out = out[len(out)-months:]
	}
	return out
}

func (s *Server) snmpCounters(c fiber.Ctx) error {
	id, err := s.snmpHistoryDevice(c)
	if err != nil {
		return err
	}
	raw, present := lastQuery(c, "months")
	if !present {
		raw = "12"
	}
	months, message := snmpHistoryWindow(raw, "months", 36)
	if message != "" {
		return c.Status(400).JSON(message)
	}
	rows := []snmpCounterReading{}
	err = s.DB.WithContext(c.Context()).Raw(`
 SELECT timestamp,value,false AS reset FROM qdt_snmp_snmpreading
 WHERE device_id=? AND metric='pages.total' AND value IS NOT NULL
 UNION ALL SELECT timestamp,value,reset FROM go_snmp_counter_monthly WHERE device_id=?
 ORDER BY timestamp`, id, id).Scan(&rows).Error
	if err != nil {
		return err
	}
	return c.JSON(snmpCounterMonths(rows, int(months)))
}
