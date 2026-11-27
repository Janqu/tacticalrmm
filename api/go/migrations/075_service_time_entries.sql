CREATE TABLE IF NOT EXISTS go_service_time_entry (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 work_date date NOT NULL,
 minutes integer NOT NULL CHECK (minutes BETWEEN 1 AND 1440),
 description text NOT NULL CHECK (length(trim(description)) BETWEEN 1 AND 10000),
 author text NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now(),
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS go_service_time_entry_record ON go_service_time_entry(record_id,id DESC);
