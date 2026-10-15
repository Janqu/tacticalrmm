-- Alarm link for blocked USB devices and the agent's last USB snapshot.
ALTER TABLE go_usb_event
  ADD COLUMN IF NOT EXISTS alert_id integer REFERENCES alerts_alert(id) ON DELETE SET NULL;
ALTER TABLE agents_agent
  ADD COLUMN IF NOT EXISTS usb_snapshot jsonb;
CREATE INDEX IF NOT EXISTS go_usb_event_alert ON go_usb_event (alert_id) WHERE alert_id IS NOT NULL;
