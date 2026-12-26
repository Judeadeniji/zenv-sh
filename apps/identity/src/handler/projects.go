// upsertProjectKeyGrant inserts or updates a project_key_grants row on (project_id, org_id, user_id).
// If orgID is provided, it inserts an org-scoped grant; otherwise it falls back to user-scoped.
func upsertProjectKeyGrant(ctx context.Context, db qrm.Executable, projectID, orgID uuid.UUID, userID uuid.UUID, wrappedKey []byte) error {
	now := time.Now().UTC()
	if orgID != uuid.Nil {
		// Org-scoped grant: INSERT/UPDATE on (project_id, org_id)
		_, err := table.ProjectKeyGrants.INSERT(
			table.ProjectKeyGrants.ID,
			table.ProjectKeyGrants.ProjectID,
			table.ProjectKeyGrants.OrgID,
			table.ProjectKeyGrants.UserID,
			table.ProjectKeyGrants.WrappedProjectVaultKey,
			table.ProjectKeyGrants.GrantedAt,
		).VALUES(
			uuid.New(),
			projectID,
			orgID,
			userID,
			wrappedKey,
			now,
		).ON_CONFLICT(table.ProjectKeyGrants.ProjectID, table.ProjectKeyGrants.OrgID).
			DO_UPDATE(SET(
				table.ProjectKeyGrants.WrappedProjectVaultKey.SET(table.ProjectKeyGrants.EXCLUDED.WrappedProjectVaultKey),
				table.ProjectKeyGrants.GrantedAt.SET(TimestampzT(now)),
			)).
			ExecContext(ctx, db)
		return err
	}
	
	// User-scoped grant (fallback): INSERT/UPDATE on (project_id, user_id)
	_, err := table.ProjectKeyGrants.INSERT(
		table.ProjectKeyGrants.ID,
		table.ProjectKeyGrants.ProjectID,
		table.ProjectKeyGrants.UserID,
		table.ProjectKeyGrants.WrappedProjectVaultKey,
		table.ProjectKeyGrants.GrantedAt,
	).VALUES(
		uuid.New(),
		projectID,
		userID,
		wrappedKey,
		now,
	).ON_CONFLICT(table.ProjectKeyGrants.ProjectID, table.ProjectKeyGrants.UserID).
		DO_UPDATE(SET(
			table.ProjectKeyGrants.WrappedProjectVaultKey.SET(table.ProjectKeyGrants.EXCLUDED.WrappedProjectVaultKey),
			table.ProjectKeyGrants.GrantedAt.SET(TimestampzT(now)),
		)).
		ExecContext(ctx, db)
	return err
}