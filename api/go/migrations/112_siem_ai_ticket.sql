ALTER TABLE go_siem_alert
 ADD COLUMN ai_assessment text NOT NULL DEFAULT '',
 ADD COLUMN ai_ticket_recommended boolean NOT NULL DEFAULT false,
 ADD COLUMN ai_model text NOT NULL DEFAULT '',
 ADD COLUMN ai_record_id bigint REFERENCES go_service_record(id) ON DELETE SET NULL;
CREATE INDEX go_siem_related_ticket ON go_siem_alert(agent_id,site_id,vector,time) WHERE ai_record_id IS NOT NULL;
