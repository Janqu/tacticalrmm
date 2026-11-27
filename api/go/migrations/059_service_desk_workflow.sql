ALTER TABLE go_service_record
 ADD COLUMN IF NOT EXISTS assignee_id bigint REFERENCES accounts_user(id) ON DELETE SET NULL,
 ADD COLUMN IF NOT EXISTS team varchar(80) NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS ticket_type text NOT NULL DEFAULT 'question' CHECK(ticket_type IN ('question','incident','problem','task')),
 ADD COLUMN IF NOT EXISTS tags jsonb NOT NULL DEFAULT '[]'::jsonb CHECK(jsonb_typeof(tags)='array'),
 ADD COLUMN IF NOT EXISTS due_at timestamptz;
CREATE INDEX IF NOT EXISTS go_service_record_assignee ON go_service_record(assignee_id,status,updated_at DESC) WHERE kind='tickets';
CREATE INDEX IF NOT EXISTS go_service_record_due ON go_service_record(due_at) WHERE kind='tickets' AND status<>'closed' AND due_at IS NOT NULL;
