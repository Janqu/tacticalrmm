ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS body_format text NOT NULL DEFAULT 'markdown' CHECK (body_format IN ('markdown','tiptap'));
ALTER TABLE go_service_record ADD COLUMN IF NOT EXISTS body_text text NOT NULL DEFAULT '';
ALTER TABLE go_service_article_revision ADD COLUMN IF NOT EXISTS body_format text NOT NULL DEFAULT 'markdown' CHECK (body_format IN ('markdown','tiptap'));
