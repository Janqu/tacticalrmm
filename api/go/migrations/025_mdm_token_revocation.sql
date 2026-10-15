ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS enrollment_revoke_requested_at timestamptz;
ALTER TABLE qdt_mdm_device ADD COLUMN IF NOT EXISTS enrollment_revoked_at timestamptz;

ALTER TABLE qdt_mdm_event DROP CONSTRAINT IF EXISTS qdt_mdm_event_action_check;
ALTER TABLE qdt_mdm_event ADD CONSTRAINT qdt_mdm_event_action_check
    CHECK (action IN ('add','modify','delete','enroll','enroll_failed','sync','revoke_requested','token_revoked'));
