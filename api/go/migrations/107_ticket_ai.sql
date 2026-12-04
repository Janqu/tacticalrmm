-- AI ticket assistant: one row per analysis (job + result + feedback), a singleton setting for
-- automatic analysis of new tickets, and German full-text indexes for documentation and solved
-- tickets. Additive and idempotent. The index expressions must stay identical to
-- ticketAIArticleDoc / ticketAITicketDoc in internal/httpapi/service_ticket_ai.go.
-- left(...,100000) keeps every tsvector below PostgreSQL's 1 MB limit, so no insert can fail.
CREATE TABLE IF NOT EXISTS go_service_ticket_ai (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 state text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','done','failed')),
 provider text NOT NULL,
 model text NOT NULL DEFAULT '',
 created_by text NOT NULL,
 user_id bigint,
 created_at timestamptz NOT NULL DEFAULT now(),
 finished_at timestamptz,
 ticket_version bigint NOT NULL,
 last_comment_id bigint NOT NULL DEFAULT 0,
 result jsonb,
 article_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
 retrieved_ids jsonb NOT NULL DEFAULT '[]'::jsonb,
 error text NOT NULL DEFAULT '',
 feedback smallint CHECK (feedback IN (-1,1)),
 feedback_by text NOT NULL DEFAULT '',
 feedback_at timestamptz
);
CREATE INDEX IF NOT EXISTS go_service_ticket_ai_record ON go_service_ticket_ai(record_id,id DESC);
CREATE INDEX IF NOT EXISTS go_service_ticket_ai_user ON go_service_ticket_ai(user_id,created_at) WHERE user_id IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS go_service_ticket_ai_pending ON go_service_ticket_ai(record_id) WHERE state='pending';

CREATE TABLE IF NOT EXISTS go_service_ticket_ai_config (
 id smallint PRIMARY KEY DEFAULT 1 CHECK (id=1),
 auto_analyze boolean NOT NULL DEFAULT false,
 updated_by text NOT NULL DEFAULT '',
 updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO go_service_ticket_ai_config(id) VALUES(1) ON CONFLICT DO NOTHING;

CREATE INDEX IF NOT EXISTS go_service_record_article_fts ON go_service_record USING gin
 ((setweight(to_tsvector('german'::regconfig, title), 'A') || setweight(to_tsvector('german'::regconfig, left(CASE WHEN body_format='tiptap' THEN body_text ELSE body END, 100000)), 'D')))
 WHERE kind='articles';
CREATE INDEX IF NOT EXISTS go_service_record_ticket_fts ON go_service_record USING gin
 ((setweight(to_tsvector('german'::regconfig, title), 'A') || setweight(to_tsvector('german'::regconfig, left(body, 100000)), 'D')))
 WHERE kind='tickets';

-- Production: the tables belong to postgres, the API runs as cetvwjar.
DO $$
BEGIN
 IF EXISTS (SELECT 1 FROM pg_roles WHERE rolname='cetvwjar') THEN
  GRANT SELECT, INSERT, UPDATE ON go_service_ticket_ai TO cetvwjar;
  GRANT USAGE, SELECT ON SEQUENCE go_service_ticket_ai_id_seq TO cetvwjar;
  GRANT SELECT, INSERT, UPDATE ON go_service_ticket_ai_config TO cetvwjar;
 END IF;
END $$;
