-- Sender verification for inbound service-desk mail (Authentication-Results
-- of our own receiving server). Idempotent.
ALTER TABLE go_service_inbound ADD COLUMN IF NOT EXISTS sender_verification text NOT NULL DEFAULT 'unknown';
-- The inbox had a trusted authserv-id when the mail arrived: unverified mail waits for review.
ALTER TABLE go_service_inbound ADD COLUMN IF NOT EXISTS verification_enforced boolean NOT NULL DEFAULT false;
ALTER TABLE go_service_inbound ADD COLUMN IF NOT EXISTS review_approved boolean NOT NULL DEFAULT false;
ALTER TABLE go_service_inbound DROP CONSTRAINT IF EXISTS go_service_inbound_state_check;
ALTER TABLE go_service_inbound ADD CONSTRAINT go_service_inbound_state_check CHECK (state IN ('pending','imported','ignored','review','rejected'));

-- pass, fail, unknown or approved (released from review by an admin); '' for non-mail entries.
ALTER TABLE go_service_comment ADD COLUMN IF NOT EXISTS sender_verification text NOT NULL DEFAULT '';
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS sender_verification text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS go_service_mail_review (
 id bigserial PRIMARY KEY,
 inbound_id bigint NOT NULL UNIQUE REFERENCES go_service_inbound(id) ON DELETE CASCADE,
 mailbox text NOT NULL,
 sender text NOT NULL,
 subject text NOT NULL,
 body text NOT NULL,
 contact_id bigint REFERENCES go_service_contact(id) ON DELETE SET NULL,
 record_id bigint REFERENCES go_service_record(id) ON DELETE SET NULL,
 verification text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
