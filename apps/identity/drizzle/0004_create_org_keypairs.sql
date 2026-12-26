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

-- Additional unique constraint for org-scoped grants. NULLs are distinct in
-- Postgres, so existing user-scoped rows coexist with future org-scoped rows.
-- Kept as a plain index (not unique) until org grants are enforced.
CREATE INDEX IF NOT EXISTS idx_project_key_grants_org_id ON project_key_grants(org_id);
