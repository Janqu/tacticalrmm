-- SMTP has no idempotency key. A committed 'sending' claim is never retried.
CREATE TABLE IF NOT EXISTS qdt_email_delivery_queue (
 alert_id integer NOT NULL REFERENCES alerts_alert(id) ON DELETE CASCADE,
 recovery boolean NOT NULL,
 state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','sending','sent','failed','cancelled')),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT (now() + interval '10 minutes'),
 attempted_at timestamptz,
 completed_at timestamptz,
 last_error text NOT NULL DEFAULT '',
 PRIMARY KEY(alert_id,recovery)
);
CREATE INDEX IF NOT EXISTS qdt_email_delivery_pending ON qdt_email_delivery_queue(created_at) WHERE state='pending';
