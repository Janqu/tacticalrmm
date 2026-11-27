package httpapi

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Janqu/qdt-rmm-go/internal/jobs"
)

func TestSNMPRetentionPostgres(t *testing.T) {
	db := healthReportTestDB(t)
	exec := func(sql string) {
		t.Helper()
		if err := db.Exec(sql).Error; err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE qdt_snmp_snmpdevice(id bigint PRIMARY KEY);
 CREATE TABLE qdt_snmp_snmpreading(id bigserial PRIMARY KEY,device_id bigint,metric text,value double precision,text text,timestamp timestamptz);
 INSERT INTO qdt_snmp_snmpdevice VALUES(1),(2);
 INSERT INTO qdt_snmp_snmpreading(device_id,metric,value,timestamp) VALUES
 (1,'pages.total',100,'2026-08-31'),(1,'pages.total',120,'2026-09-01'),
 (1,'pages.total',10,'2026-09-02'),(1,'pages.total',130,'2026-09-03'),
 (1,'pages.total',150,'2026-10-15'),
 (1,'temperature',10,'2026-10-01 10:01Z'),(1,'temperature',30,'2026-10-01 10:30Z'),
 (1,'temperature',40,'2026-10-15'),(2,'temperature',1,'2024-01-01');`)
	migration, err := os.ReadFile("../../migrations/041_snmp_retention.sql")
	if err != nil {
		t.Fatal(err)
	}
	exec(string(migration))
	now := time.Date(2026, 10, 16, 12, 0, 0, 0, time.UTC)
	report, err := jobs.Housekeeping(context.Background(), db, "prune-snmp-readings", now, 0, true)
	if err != nil || report.Eligible != 7 || report.Updated != 0 {
		t.Fatalf("dry run: %+v %v", report, err)
	}
	report, err = jobs.Housekeeping(context.Background(), db, "prune-snmp-readings", now, 0, false)
	if err != nil || report.Updated != 7 {
		t.Fatalf("prune: %+v %v", report, err)
	}
	var result struct {
		Samples                   int64
		Average, Minimum, Maximum float64
	}
	if err := db.Raw("SELECT samples,total/samples AS average,minimum,maximum FROM go_snmp_hourly WHERE metric='temperature'").Scan(&result).Error; err != nil {
		t.Fatal(err)
	}
	if result.Samples != 2 || result.Average != 20 || result.Minimum != 10 || result.Maximum != 30 {
		t.Fatalf("hourly: %+v", result)
	}
	var rows []snmpCounterReading
	if err := db.Raw(`SELECT timestamp,value,reset FROM go_snmp_counter_monthly UNION ALL
 SELECT timestamp,value,false FROM qdt_snmp_snmpreading WHERE metric='pages.total' ORDER BY timestamp`).Scan(&rows).Error; err != nil {
		t.Fatal(err)
	}
	months := snmpCounterMonths(rows, 12)
	if len(months) != 3 || !months[1].Reset || months[1].Pages != nil || months[2].Pages == nil || string(*months[2].Pages) != "20" {
		t.Fatalf("counter reset: %+v", months)
	}
	report, err = jobs.Housekeeping(context.Background(), db, "prune-snmp-readings", now, 0, false)
	if err != nil || report.Updated != 0 {
		t.Fatalf("repeat: %+v %v", report, err)
	}
	// Late inserts must not replace the newest sample, but must be archived exactly once.
	exec(`INSERT INTO qdt_snmp_snmpreading(device_id,metric,value,timestamp) VALUES(1,'temperature',20,'2026-10-01 10:20Z')`)
	var latest float64
	if err := db.Raw("SELECT value FROM go_snmp_latest WHERE device_id=1 AND metric='temperature'").Scan(&latest).Error; err != nil {
		t.Fatal(err)
	}
	if latest != 40 {
		t.Fatalf("latest regressed: %v", latest)
	}
	if _, err = jobs.Housekeeping(context.Background(), db, "prune-snmp-readings", now, 0, false); err != nil {
		t.Fatal(err)
	}
	var samples int64
	db.Raw("SELECT samples FROM go_snmp_hourly WHERE device_id=1 AND metric='temperature'").Scan(&samples)
	if samples != 3 {
		t.Fatalf("late sample count: %d", samples)
	}
	exec("DELETE FROM qdt_snmp_snmpdevice WHERE id=1")
	for _, table := range []string{"go_snmp_latest", "go_snmp_hourly", "go_snmp_counter_monthly"} {
		var count int64
		if err := db.Table(table).Where("device_id=1").Count(&count).Error; err != nil || count != 0 {
			t.Fatalf("cascade %s: %d %v", table, count, err)
		}
	}
}
