-- Documentation media: videos (multipart upload, chunk-encrypted S3 objects with a
-- non-destructive edit list) and sanitized animated SVGs, both owned by one article.
-- Objects live below <prefix>/docmedia/ (never below attachments/, whose janitor would
-- remove them). Rows vanish with their article (ON DELETE CASCADE); the janitor then
-- deletes the orphaned object after a grace period. detached_at marks media no longer
-- referenced by the article body; the janitor removes them 24 hours later.
-- Articles also get a draft flag (drafts are never shown in the portal or the Hilfe app)
-- and a manual position within their category. Additive and idempotent.
CREATE TABLE IF NOT EXISTS go_service_article_media (
 id bigserial PRIMARY KEY,
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE CASCADE,
 kind text NOT NULL CHECK (kind IN ('video','svg')),
 name text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
 mime text NOT NULL DEFAULT '',
 size bigint NOT NULL CHECK (size BETWEEN 1 AND 10737418240),
 storage text NOT NULL DEFAULT 'uploading' CHECK (storage IN ('uploading','s3')),
 object_key text NOT NULL UNIQUE,
 key_id text NOT NULL,
 enc_key bytea NOT NULL,
 enc_header bytea,
 upload_id text,
 part_size integer NOT NULL DEFAULT 0,
 parts_done integer NOT NULL DEFAULT 0,
 etags jsonb NOT NULL DEFAULT '[]'::jsonb,
 edit_list jsonb,
 scan_status text NOT NULL DEFAULT 'pending' CHECK (scan_status IN ('pending','clean','infected','unscanned','too_large')),
 scan_scope text NOT NULL DEFAULT '' CHECK (scan_scope IN ('','full','head_tail')),
 scan_signature text NOT NULL DEFAULT '',
 scan_attempts integer NOT NULL DEFAULT 0,
 scanned_at timestamptz,
 detached_at timestamptz,
 created_by text NOT NULL DEFAULT '',
 created_at timestamptz NOT NULL DEFAULT now(),
 completed_at timestamptz
);
CREATE INDEX IF NOT EXISTS go_service_article_media_record ON go_service_article_media(record_id, id);
CREATE INDEX IF NOT EXISTS go_service_article_media_queue ON go_service_article_media(id) WHERE storage='s3' AND scan_status IN ('pending','unscanned');
CREATE INDEX IF NOT EXISTS go_service_article_media_stale ON go_service_article_media(created_at) WHERE storage='uploading';
CREATE INDEX IF NOT EXISTS go_service_article_media_detached ON go_service_article_media(detached_at) WHERE detached_at IS NOT NULL;

ALTER TABLE go_service_record
 ADD COLUMN IF NOT EXISTS article_draft boolean NOT NULL DEFAULT false,
 ADD COLUMN IF NOT EXISTS article_position integer NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS go_service_record_article_order ON go_service_record(category, article_position, id) WHERE kind='articles';
