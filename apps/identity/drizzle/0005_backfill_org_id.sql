-- Backfill migration: populate org_id for existing project_key_grants and add unique constraint
-- This should be run once after org_id column is added and projects have org_id populated

-- 1. Backfill existing project_key_grants rows
UPDATE project_key_grants
SET org_id = (
  SELECT organization_id
  FROM projects
  WHERE projects.id = project_key_grants.project_id
)
WHERE org_id IS NULL;

-- 2. Add unique constraint for org-scoped grants (project_id, org_id)
-- 0004 also adds this constraint; guard so fresh databases do not duplicate it.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'project_key_grants_project_id_org_id_key'
          AND conrelid = 'project_key_grants'::regclass
    ) THEN
        ALTER TABLE project_key_grants
        ADD CONSTRAINT project_key_grants_project_id_org_id_key UNIQUE (project_id, org_id);
    END IF;
END $$;

-- 3. Create index for org-scoped lookups
CREATE INDEX IF NOT EXISTS idx_project_key_grants_org_id ON project_key_grants(org_id);
