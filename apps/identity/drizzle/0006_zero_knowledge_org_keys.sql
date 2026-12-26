-- Zero-knowledge organization keys.
--
-- 1. org_keypairs stores ONLY the client-generated organization public key.
--    The previous server-generated keypair (with plaintext private_key) is
--    discarded: old rows are unusable because no client ever held their key.
DROP TABLE IF EXISTS org_keypairs CASCADE;
CREATE TABLE org_keypairs (
    id         UUID DEFAULT gen_random_uuid() PRIMARY KEY,
    org_id     UUID NOT NULL UNIQUE REFERENCES organizations(id) ON DELETE CASCADE,
    public_key BYTEA NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_org_keypairs_org_id ON org_keypairs(org_id);

-- 2. org_key_grants stores the organization private key wrapped with a
--    member's personal public key, one row per member (server cannot unwrap).
CREATE TABLE IF NOT EXISTS org_key_grants (
    id                      UUID DEFAULT gen_random_uuid() PRIMARY KEY,
    org_id                  UUID NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
    user_id                 UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    wrapped_org_private_key BYTEA NOT NULL,
    granted_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (org_id, user_id)
);
CREATE INDEX IF NOT EXISTS idx_org_key_grants_org_id ON org_key_grants(org_id);
CREATE INDEX IF NOT EXISTS idx_org_key_grants_user_id ON org_key_grants(user_id);

-- 3. project_key_grants has two mutually exclusive scopes:
--    - org-scoped:  org_id NOT NULL, user_id NULL  (key wrapped with org public key)
--    - user-scoped: org_id NULL,     user_id NOT NULL (key wrapped with user's public key)
--    Normalize any rows written by the earlier org-scoped experiment.
UPDATE project_key_grants SET org_id = NULL WHERE org_id IS NOT NULL;
ALTER TABLE project_key_grants ALTER COLUMN user_id DROP NOT NULL;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'project_key_grants_scope_check'
          AND conrelid = 'project_key_grants'::regclass
    ) THEN
        ALTER TABLE project_key_grants
        ADD CONSTRAINT project_key_grants_scope_check
        CHECK ((org_id IS NOT NULL AND user_id IS NULL)
            OR (org_id IS NULL AND user_id IS NOT NULL));
    END IF;

    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conname = 'project_key_grants_org_id_fkey'
          AND conrelid = 'project_key_grants'::regclass
    ) THEN
        ALTER TABLE project_key_grants
        ADD CONSTRAINT project_key_grants_org_id_fkey
        FOREIGN KEY (org_id) REFERENCES organizations(id) ON DELETE CASCADE;
    END IF;
END $$;
