-- Resumable onboarding state machine.
-- One row per user, created lazily on the first GET/PATCH /onboarding.
-- Stores only progress facts (never secrets, keys, or plaintext).
CREATE TABLE IF NOT EXISTS onboarding_states (
    id                  UUID DEFAULT gen_random_uuid() PRIMARY KEY,
    user_id             UUID NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    run_id              UUID NOT NULL DEFAULT gen_random_uuid(),
    invitation_id       TEXT,
    org_id              UUID REFERENCES organizations(id) ON DELETE SET NULL,
    pending_project_id  UUID,
    project_id          UUID REFERENCES projects(id) ON DELETE SET NULL,
    project_skipped     BOOLEAN NOT NULL DEFAULT false,
    import_skipped      BOOLEAN NOT NULL DEFAULT false,
    import_completed_at TIMESTAMPTZ,
    completed_at        TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_onboarding_states_user_id ON onboarding_states(user_id);
CREATE INDEX IF NOT EXISTS idx_onboarding_states_org_id ON onboarding_states(org_id);
CREATE INDEX IF NOT EXISTS idx_onboarding_states_project_id ON onboarding_states(project_id);
