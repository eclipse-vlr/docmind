ALTER TABLE documents
    ADD COLUMN chunks_done integer NOT NULL DEFAULT 0,
    ADD COLUMN chunks_total integer NOT NULL DEFAULT 0,
    ADD CONSTRAINT document_progress CHECK (chunks_done BETWEEN 0 AND chunks_total);
