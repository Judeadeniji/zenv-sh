-- Custom SQL migration file, put your code below! --
CREATE TABLE IF NOT EXISTS usage_daily (
    id         UUID DEFAULT gen_random_uuid() PRIMARY KEY,
    project_id UUID NOT NULL,
    env        TEXT NOT NULL DEFAULT 'development',
    date       DATE NOT NULL,
    requests   INTEGER NOT NULL DEFAULT 0,
    encrypted_ops INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (project_id, env, date)
);

CREATE INDEX IF NOT EXISTS idx_usage_daily_project_date ON usage_daily(project_id, date);
CREATE INDEX IF NOT EXISTS idx_usage_daily_env_date ON usage_daily(env, date);
