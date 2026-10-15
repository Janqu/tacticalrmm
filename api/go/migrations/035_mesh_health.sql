-- Agent-reported MeshAgent lifecycle diagnostics (not KVM/capture).
ALTER TABLE agents_agent
  ADD COLUMN IF NOT EXISTS mesh_health jsonb;
