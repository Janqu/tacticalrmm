-- Free-form device tags; bulk actions can target every agent carrying one.
ALTER TABLE agents_agent ADD COLUMN IF NOT EXISTS tags text[] NOT NULL DEFAULT '{}';
CREATE INDEX IF NOT EXISTS agents_agent_tags_gin ON agents_agent USING gin (tags);
