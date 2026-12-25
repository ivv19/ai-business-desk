CREATE TABLE IF NOT EXISTS desk_content (
    id TEXT PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL,
    data JSONB NOT NULL
);

CREATE TABLE IF NOT EXISTS desk_content_plans (
    channel TEXT PRIMARY KEY,
    enabled BOOLEAN NOT NULL,
    template_id TEXT NOT NULL REFERENCES desk_content(id),
    interval_days INTEGER NOT NULL CHECK (interval_days BETWEEN 1 AND 90),
    next_run_at TIMESTAMPTZ NOT NULL,
    last_draft_id TEXT REFERENCES desk_content(id)
);

CREATE INDEX IF NOT EXISTS desk_content_scheduled ON desk_content ((data->>'scheduled_at'), id)
WHERE data->>'status' = 'approved' AND data->>'scheduled_at' IS NOT NULL;

CREATE TABLE IF NOT EXISTS desk_content_analyses (
    id TEXT PRIMARY KEY,
    created_at TIMESTAMPTZ NOT NULL,
    data JSONB NOT NULL
);
