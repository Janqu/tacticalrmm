CREATE TABLE IF NOT EXISTS go_service_record (
 id bigserial PRIMARY KEY, kind text NOT NULL CHECK(kind IN ('tickets','articles')),
 site_id bigint NOT NULL REFERENCES clients_site(id) ON DELETE RESTRICT,
 agent_id bigint REFERENCES agents_agent(id) ON DELETE SET NULL,
 title varchar(200) NOT NULL CHECK(length(trim(title))>0), body text NOT NULL,
 status text NOT NULL CHECK(status IN ('open','progress','waiting','closed')),
 priority text NOT NULL CHECK(priority IN ('low','normal','high','urgent')),
 category varchar(80) NOT NULL DEFAULT '', version bigint NOT NULL DEFAULT 1,
 author text NOT NULL, created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_service_record_scope ON go_service_record(kind,site_id,updated_at DESC,id DESC);
CREATE TABLE IF NOT EXISTS go_service_comment (
 id bigserial PRIMARY KEY, record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 body text NOT NULL CHECK(length(trim(body)) BETWEEN 1 AND 10000), author text NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_service_comment_record ON go_service_comment(record_id,id);
