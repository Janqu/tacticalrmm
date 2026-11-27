CREATE TABLE IF NOT EXISTS go_service_article_revision (
 record_id bigint NOT NULL REFERENCES go_service_record(id) ON DELETE RESTRICT,
 version bigint NOT NULL CHECK (version > 0),
 title varchar(200) NOT NULL,
 body text NOT NULL,
 category varchar(80) NOT NULL DEFAULT '',
 tags jsonb NOT NULL DEFAULT '[]'::jsonb,
 edited_by text NOT NULL DEFAULT '',
 saved_at timestamptz NOT NULL,
 PRIMARY KEY (record_id, version)
);
-- Existing articles start with their currently available version. Earlier
-- contents and the identity of their last editor cannot be reconstructed.
INSERT INTO go_service_article_revision(record_id,version,title,body,category,tags,saved_at)
SELECT id,version,title,body,category,tags,updated_at FROM go_service_record WHERE kind='articles'
ON CONFLICT (record_id,version) DO NOTHING;
