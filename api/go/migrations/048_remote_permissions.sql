-- Null/missing flags retain legacy remote permissions; explicit false refines can_use_mesh.
ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_remote_input boolean DEFAULT true;
ALTER TABLE accounts_role ADD COLUMN IF NOT EXISTS can_remote_clipboard boolean DEFAULT true;
