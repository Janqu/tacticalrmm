ALTER TABLE go_service_whatsapp_message ADD COLUMN IF NOT EXISTS provider text NOT NULL DEFAULT 'meta';
ALTER TABLE go_service_whatsapp_message DROP CONSTRAINT IF EXISTS go_service_message_provider_check;
ALTER TABLE go_service_whatsapp_message ADD CONSTRAINT go_service_message_provider_check CHECK(provider IN ('meta','telegram','twilio'));
CREATE INDEX IF NOT EXISTS go_service_message_provider_thread ON go_service_whatsapp_message(provider,record_id,id);
