-- Staff can forbid customer power actions (single device and tag groups) per agent.
-- Servers are always locked in code, whatever this flag says.
ALTER TABLE agents_agent ADD COLUMN IF NOT EXISTS portal_power_locked boolean NOT NULL DEFAULT false;
