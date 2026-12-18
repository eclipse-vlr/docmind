CREATE TABLE question_history (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    created_at timestamptz NOT NULL DEFAULT now(),
    question text NOT NULL,
    document_ids uuid[] NOT NULL,
    result jsonb NOT NULL
);
CREATE INDEX history_documents ON question_history USING gin(document_ids);
