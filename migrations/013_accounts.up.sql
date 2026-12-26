CREATE TABLE account_settings (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    required boolean NOT NULL DEFAULT false
);
INSERT INTO account_settings DEFAULT VALUES;

-- Preserve the private, pre-account library. Never assign it to the first login.
ALTER TABLE documents ADD COLUMN account text NOT NULL DEFAULT 'owner';
ALTER TABLE question_history ADD COLUMN account text NOT NULL DEFAULT 'owner';
ALTER TABLE ai_usage_calls ADD COLUMN account text NOT NULL DEFAULT 'owner';

DROP INDEX documents_content_hash;
CREATE UNIQUE INDEX documents_account_hash ON documents(account, content_hash)
    WHERE content_hash IS NOT NULL;
CREATE INDEX documents_account_created ON documents(account, created_at DESC, id DESC);
CREATE INDEX history_account_created ON question_history(account, id DESC);
CREATE INDEX usage_account_day ON ai_usage_calls(account, day);
