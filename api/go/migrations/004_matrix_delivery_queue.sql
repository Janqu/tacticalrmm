-- Native-only outbox: never adopt pre-existing Python delivery backlog.
CREATE TABLE IF NOT EXISTS qdt_matrix_delivery_queue (
 delivery_id integer PRIMARY KEY REFERENCES alerts_matrixdelivery(id) ON DELETE CASCADE,
 state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','sent','failed','cancelled')),
 attempts integer NOT NULL DEFAULT 0 CHECK (attempts >= 0),
 created_at timestamptz NOT NULL DEFAULT now(),
 expires_at timestamptz NOT NULL DEFAULT (now() + interval '10 minutes'),
 next_attempt_at timestamptz NOT NULL DEFAULT now(),
 homeserver text NOT NULL,
 room_id text NOT NULL,
 token_key text NOT NULL
);
CREATE INDEX IF NOT EXISTS qdt_matrix_queue_pending ON qdt_matrix_delivery_queue(next_attempt_at,delivery_id) WHERE state='pending';
