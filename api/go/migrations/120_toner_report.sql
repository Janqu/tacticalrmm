-- Weekly toner report (PDF by mail), opt-in per portal contact. toner_report_sent_at
-- marks the last weekly slot handled, so a slot is claimed once across all workers.
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS toner_report boolean NOT NULL DEFAULT false;
ALTER TABLE go_service_contact ADD COLUMN IF NOT EXISTS toner_report_sent_at timestamptz;
