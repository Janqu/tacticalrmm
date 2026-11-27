ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_use_mcp boolean NOT NULL DEFAULT false;
ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_write_mcp boolean NOT NULL DEFAULT false;
ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_mcp_run_commands boolean NOT NULL DEFAULT false;
ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_mcp_run_scripts boolean NOT NULL DEFAULT false;
