-- Einwilligung am Gerät vor einer Fernwartung. NULL = von der nächsthöheren Ebene übernehmen;
-- ohne Zeile gilt der eingebaute Standard (mode=off). scope_id ist bei 'global' immer 0.
CREATE TABLE IF NOT EXISTS qdt_remote_consent (
 scope text NOT NULL CHECK (scope IN ('global','client','site','agent')),
 scope_id bigint NOT NULL,
 mode text CHECK (mode IN ('off','ask')),
 on_timeout text CHECK (on_timeout IN ('deny','allow')),
 on_no_user text CHECK (on_no_user IN ('deny','allow')),
 timeout_seconds integer CHECK (timeout_seconds BETWEEN 10 AND 120),
 updated_by text NOT NULL,
 updated_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (scope, scope_id),
 CHECK (scope <> 'global' OR scope_id = 0)
);
