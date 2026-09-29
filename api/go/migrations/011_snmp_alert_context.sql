-- Preserve scope and delivery provenance after the open metric link is removed.
CREATE TABLE IF NOT EXISTS qdt_snmp_alert_context (
 alert_id integer PRIMARY KEY REFERENCES alerts_alert(id) ON DELETE CASCADE,
 device_id bigint REFERENCES qdt_snmp_snmpdevice(id) ON DELETE SET NULL,
 site_id bigint NOT NULL
);
CREATE INDEX IF NOT EXISTS qdt_snmp_alert_context_device ON qdt_snmp_alert_context(device_id);
