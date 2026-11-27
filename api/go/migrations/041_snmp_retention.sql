-- Apply transactionally before deploying the readers. No historical rows are deleted here.
CREATE TABLE go_snmp_latest (
 device_id bigint NOT NULL REFERENCES qdt_snmp_snmpdevice(id) ON DELETE CASCADE,
 metric varchar(100) NOT NULL, value double precision, text text,
 timestamp timestamptz NOT NULL, reading_id bigint NOT NULL,
 PRIMARY KEY(device_id, metric)
);
CREATE FUNCTION go_snmp_capture_latest() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 INSERT INTO go_snmp_latest VALUES (NEW.device_id,NEW.metric,NEW.value,NEW.text,NEW.timestamp,NEW.id)
 ON CONFLICT(device_id,metric) DO UPDATE SET value=EXCLUDED.value,text=EXCLUDED.text,
 timestamp=EXCLUDED.timestamp,reading_id=EXCLUDED.reading_id
 WHERE (EXCLUDED.timestamp,EXCLUDED.reading_id) > (go_snmp_latest.timestamp,go_snmp_latest.reading_id);
 RETURN NEW;
END $$;
CREATE TRIGGER go_snmp_capture_latest AFTER INSERT ON qdt_snmp_snmpreading
 FOR EACH ROW EXECUTE FUNCTION go_snmp_capture_latest();
INSERT INTO go_snmp_latest
 SELECT DISTINCT ON(device_id,metric) device_id,metric,value,text,timestamp,id
 FROM qdt_snmp_snmpreading ORDER BY device_id,metric,timestamp DESC,id DESC
 ON CONFLICT(device_id,metric) DO NOTHING;

CREATE TABLE go_snmp_hourly (
 device_id bigint NOT NULL REFERENCES qdt_snmp_snmpdevice(id) ON DELETE CASCADE,
 metric varchar(100) NOT NULL, hour timestamptz NOT NULL,
 minimum double precision, maximum double precision, total double precision,
 samples bigint NOT NULL, value double precision, text text, timestamp timestamptz NOT NULL,
 PRIMARY KEY(device_id,metric,hour)
);
CREATE TABLE go_snmp_counter_monthly (
 device_id bigint NOT NULL REFERENCES qdt_snmp_snmpdevice(id) ON DELETE CASCADE,
 month timestamptz NOT NULL, value double precision NOT NULL,
 timestamp timestamptz NOT NULL, reset boolean NOT NULL,
 PRIMARY KEY(device_id,month)
);

-- Called only by the explicit housekeeping job; failure rolls back aggregation AND deletion.
CREATE FUNCTION go_snmp_retention(at_time timestamptz) RETURNS bigint LANGUAGE plpgsql SET timezone='UTC' AS $$
DECLARE
 cutoff timestamptz := date_trunc('hour',at_time AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' - interval '7 days';
 removed bigint;
BEGIN
 -- Serialize pruning and ingestion so a late insert cannot escape aggregation before deletion.
 LOCK TABLE qdt_snmp_snmpreading IN SHARE ROW EXCLUSIVE MODE;
 INSERT INTO go_snmp_hourly
 SELECT device_id,metric,date_trunc('hour',timestamp AT TIME ZONE 'UTC') AT TIME ZONE 'UTC',
 min(value),max(value),sum(value),count(value),
 (array_agg(value ORDER BY timestamp DESC,id DESC))[1],
 (array_agg(text ORDER BY timestamp DESC,id DESC))[1],max(timestamp)
 FROM qdt_snmp_snmpreading WHERE timestamp<cutoff AND timestamp>=at_time-interval '90 days'
 GROUP BY device_id,metric,3
 ON CONFLICT(device_id,metric,hour) DO UPDATE SET
 minimum=least(go_snmp_hourly.minimum,EXCLUDED.minimum),maximum=greatest(go_snmp_hourly.maximum,EXCLUDED.maximum),
 total=coalesce(go_snmp_hourly.total,0)+coalesce(EXCLUDED.total,0),samples=go_snmp_hourly.samples+EXCLUDED.samples,
 value=CASE WHEN EXCLUDED.timestamp>=go_snmp_hourly.timestamp THEN EXCLUDED.value ELSE go_snmp_hourly.value END,
 text=CASE WHEN EXCLUDED.timestamp>=go_snmp_hourly.timestamp THEN EXCLUDED.text ELSE go_snmp_hourly.text END,
 timestamp=greatest(go_snmp_hourly.timestamp,EXCLUDED.timestamp);

 INSERT INTO go_snmp_counter_monthly
 WITH samples AS (
  SELECT device_id,timestamp,value,false AS reset,id FROM qdt_snmp_snmpreading
  WHERE metric='pages.total' AND value IS NOT NULL AND timestamp<cutoff
  UNION ALL SELECT device_id,timestamp,value,reset,0 FROM go_snmp_counter_monthly
 ), ordered AS (
  SELECT *,lag(value) OVER(PARTITION BY device_id ORDER BY timestamp,id) AS previous FROM samples
 )
 SELECT device_id,date_trunc('month',timestamp AT TIME ZONE 'UTC') AT TIME ZONE 'UTC',
 (array_agg(value ORDER BY timestamp DESC,id DESC))[1],max(timestamp),bool_or(reset OR coalesce(value<previous,false))
 FROM ordered GROUP BY device_id,2
 ON CONFLICT(device_id,month) DO UPDATE SET value=EXCLUDED.value,timestamp=EXCLUDED.timestamp,reset=EXCLUDED.reset;

 DELETE FROM qdt_snmp_snmpreading WHERE timestamp<cutoff;
 GET DIAGNOSTICS removed = ROW_COUNT;
 DELETE FROM go_snmp_hourly WHERE hour<at_time-interval '90 days';
 -- Keep a preceding month as the baseline for twelve monthly deltas.
 DELETE FROM go_snmp_counter_monthly WHERE month <
 (date_trunc('month',at_time AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')-interval '12 months';
 RETURN removed;
END $$;
