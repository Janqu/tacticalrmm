-- Personal filter presets; the authenticated account is the only owner.
CREATE TABLE IF NOT EXISTS go_service_saved_views (
    user_id bigint PRIMARY KEY REFERENCES accounts_user(id) ON DELETE CASCADE,
    version bigint NOT NULL CHECK (version > 0),
    views jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(views) = 'array' AND jsonb_array_length(views) <= 20),
    updated_at timestamptz NOT NULL DEFAULT now()
);
