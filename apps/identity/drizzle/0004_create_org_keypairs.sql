-- Custom SQL migration file, put your code below! --
CREATE TABLE IF NOT EXISTS org_keypairs (
    id           UUID DEFAULT gen_random_uuid() PRIMARY KEY,
    org_id       UUID NOT NULL UNIQUE,
    public_key   BYTEA NOT NULL,
    private_key  BYTEA NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_org_keypairs_org_id ON org_keypairs(org_id);

-- Add org_id column to project_key_grants (nullable — org-scoped grants are opt-in for now)
ALTER TABLE project_key_grants ADD COLUMN IF NOT EXISTS org_id UUID;

-- Additional index for org-scoped grants
CREATE INDEX IF NOT EXISTS idx_project_key_grants_org_id ON project_key_grants(org_id);
-- Unique constraint for org-scoped grants (project_id, org_id)
ALTER TABLE project_key_grants ADD CONSTRAINT project_key_grants_project_id_org_id_key UNIQUE (project_id, org_id);
