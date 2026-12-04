-- Third AI provider "hetzner" (Hetzner AI Inference, OpenAI-compatible): token and model,
-- same types as minimax_token / minimax_model. ai_provider (varchar(20)) already fits "hetzner".
-- The model is NOT NULL DEFAULT '' so existing rows stay valid. Additive and idempotent.
-- Grants: none needed. Run as table owner (cetvwjar in production); the app role has table-level
-- privileges on core_coresettings (999-grants.sql, no column grants), which cover new columns.
ALTER TABLE core_coresettings
 ADD COLUMN IF NOT EXISTS hetzner_token character varying(255),
 ADD COLUMN IF NOT EXISTS hetzner_model character varying(255) NOT NULL DEFAULT '';
