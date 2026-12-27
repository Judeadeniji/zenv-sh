-- Backfill onboarding state for existing accounts.
-- Any user who already belongs to an organization is considered to have
-- completed onboarding and must not be sent through the new funnel.
INSERT INTO onboarding_states (
    user_id,
    run_id,
    org_id,
    completed_at,
    created_at,
    updated_at
)
SELECT
    m.user_id,
    gen_random_uuid(),
    (array_agg(m.organization_id ORDER BY m.created_at ASC, m.id ASC))[1],
    now(),
    now(),
    now()
FROM members m
WHERE NOT EXISTS (
    SELECT 1 FROM onboarding_states os WHERE os.user_id = m.user_id
)
GROUP BY m.user_id
ON CONFLICT (user_id) DO NOTHING;
