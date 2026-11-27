-- Retried verification callbacks acknowledge the original result without changing live health.
ALTER TABLE qdt_task_dispatch
 ADD COLUMN IF NOT EXISTS verification_result_hash text NOT NULL DEFAULT '';
