CREATE TABLE IF NOT EXISTS qdt_legacy_report_delivery (
 schedule_id bigint NOT NULL REFERENCES reporting_reportschedule(id) ON DELETE CASCADE,
 occurrence timestamptz NOT NULL,
 state text NOT NULL CHECK(state IN ('claimed','generated','sending','sent','failed')),
 history_id bigint REFERENCES reporting_reporthistory(id) ON DELETE SET NULL,
 completed_at timestamptz,
 last_error text NOT NULL DEFAULT '',
 PRIMARY KEY(schedule_id,occurrence)
);
CREATE TABLE IF NOT EXISTS qdt_legacy_report_artifact (
 history_id bigint PRIMARY KEY REFERENCES reporting_reporthistory(id) ON DELETE CASCADE,
 client_id bigint NOT NULL,
 site_ids jsonb NOT NULL,
 pdf bytea NOT NULL
);
