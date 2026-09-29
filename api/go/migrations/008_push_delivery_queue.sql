CREATE TABLE IF NOT EXISTS qdt_push_delivery_queue (
    id bigserial PRIMARY KEY,
    alert_id bigint NOT NULL REFERENCES alerts_alert(id) ON DELETE CASCADE,
    token_id bigint NOT NULL REFERENCES agents_pushtoken(id) ON DELETE CASCADE,
    user_id bigint NOT NULL REFERENCES accounts_user(id) ON DELETE CASCADE,
    site_id bigint NOT NULL,
    state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','sending','sent','failed','cancelled')),
    attempts integer NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL DEFAULT now() + interval '10 minutes',
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    attempted_at timestamptz,
    completed_at timestamptz,
    last_error text NOT NULL DEFAULT '',
    UNIQUE(alert_id,token_id)
);
CREATE INDEX IF NOT EXISTS qdt_push_delivery_pending ON qdt_push_delivery_queue(next_attempt_at,id) WHERE state='pending';
