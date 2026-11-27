ALTER TABLE go_service_comment ADD COLUMN IF NOT EXISTS minutes integer NOT NULL DEFAULT 0 CHECK (minutes BETWEEN 0 AND 1440);
ALTER TABLE go_service_channel_reply ADD COLUMN IF NOT EXISTS minutes integer NOT NULL DEFAULT 0 CHECK (minutes BETWEEN 0 AND 1440);
ALTER TABLE go_service_channel_reply ADD COLUMN IF NOT EXISTS status text NOT NULL DEFAULT '' CHECK (status IN ('','open','progress','waiting','closed'));
