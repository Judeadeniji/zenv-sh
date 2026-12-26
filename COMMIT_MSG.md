feat(db): add org_keypairs table, add nullable org_id to project_key_grants (infrastructure for org-scoped grants)

- Add org_keypairs table with org_id (unique), public_key (bytea), private_key (bytea), timestamps
- Add org_id column to project_key_grants (nullable)
- Update Go store layer with OrgID column and new upsert function
- Update upsertProjectKeyGrant function to support org-scoped grants
- Update handler callers to pass uuid.Nil for orgID (preserving backwards compatibility)
- Update org-keypair schema file
- Update migration file with proper schema and indexes
- Run tests to verify build and test success
- Commit changes with detailed message