-- A merged ticket stays as a closed stub pointing at the ticket that took over its history.
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS merged_into_id bigint REFERENCES go_service_record(id) ON DELETE RESTRICT;
ALTER TABLE go_service_record DROP CONSTRAINT IF EXISTS go_service_record_merge_check;
ALTER TABLE go_service_record ADD CONSTRAINT go_service_record_merge_check CHECK(merged_into_id IS NULL OR (merged_into_id<>id AND kind='tickets'));

-- kind='parent': ticket_a is the parent of ticket_b. One link per pair, one parent per ticket.
CREATE TABLE IF NOT EXISTS go_service_link (
 id bigserial PRIMARY KEY,
 ticket_a bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 ticket_b bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 kind text NOT NULL CHECK(kind IN ('parent','related')),
 actor text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 CHECK(ticket_a<>ticket_b)
);
CREATE UNIQUE INDEX IF NOT EXISTS go_service_link_pair ON go_service_link(LEAST(ticket_a,ticket_b),GREATEST(ticket_a,ticket_b));
CREATE UNIQUE INDEX IF NOT EXISTS go_service_link_parent ON go_service_link(ticket_b) WHERE kind='parent';
CREATE INDEX IF NOT EXISTS go_service_link_a ON go_service_link(ticket_a);
