-- Agent-reported Go remote-control capability snapshot.
ALTER TABLE agents_agent
  ADD COLUMN IF NOT EXISTS remote_control jsonb;
