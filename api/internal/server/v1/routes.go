package v1

import (
	"database/sql"

	"github.com/go-chi/chi/v5"
	"github.com/redis/go-redis/v9"

	"github.com/Judeadeniji/zenv-sh/api/internal/audit"
	"github.com/Judeadeniji/zenv-sh/api/internal/auth_client"
	"github.com/Judeadeniji/zenv-sh/api/internal/handler"
	"github.com/Judeadeniji/zenv-sh/api/internal/middleware"
)

// Routes mounts all /v1 endpoints onto the given router. trustedOrigins
// are the configured CORS origins; the CSRF middleware on cookie-session
// routes allowlists them so the dashboard subdomain can call the API
// subdomain in the documented topology.
func Routes(r chi.Router, db *sql.DB, rdb *redis.Client, al *audit.Writer, ac *auth_client.Client, trustedOrigins []string) {
	identity := middleware.NewIdentitySession(db, rdb, ac)
	ta := middleware.NewTokenAuth(db)
	auth := handler.NewAuthHandler(db, rdb, identity)
	recovery := handler.NewRecoveryHandler(db, identity)
	secrets := handler.NewSecretsHandler(db)
	tokens := handler.NewTokensHandler(db)
	projects := handler.NewProjectsHandler(db)
	orgs := handler.NewOrgsHandler(db)
	auditH := handler.NewAuditHandler(db, al)
	prefs := handler.NewPreferencesHandler(db)
	usage := handler.NewUsageHandler(db, rdb)
	onboard := handler.NewOnboardingHandler(db)

	// Identity session routes — verified via session cookie or Bearer token
	r.Group(func(r chi.Router) {
		r.Use(identity.RequireSession)
		r.Use(middleware.CSRF(trustedOrigins))

		r.Get("/auth/me", auth.Me)
		r.Post("/auth/setup-vault", auth.SetupVault)
		r.Post("/auth/unlock", auth.Unlock)
		r.Post("/auth/lock", auth.Lock)
		r.Put("/auth/change-vault-key", auth.ChangeVaultKey)

		// Recovery — session only (no vault unlock required)
		r.Get("/auth/recovery/status", recovery.Status)
		r.Get("/auth/recovery/kit", recovery.GetKit)
		r.Put("/auth/recovery/kit", recovery.RegenerateKit)
		r.Post("/auth/recovery/kit/recover", recovery.RecoverWithKit)
		r.Put("/auth/recovery/disable", recovery.DisableRecovery)
		r.Get("/auth/recovery/trusted-contact", recovery.Status) // reuses status for now
		r.Get("/auth/recovery/request", recovery.GetRecoveryRequest)
		r.Post("/auth/recovery/request", recovery.InitiateRecovery)
		r.Delete("/auth/recovery/request", recovery.CancelRecovery)
		r.Get("/users/public-key", recovery.GetPublicKey)

		// Onboarding — resumable flow state machine
		r.Get("/onboarding", onboard.Get)
		r.Patch("/onboarding", onboard.Patch)
	})

	// Dashboard routes — require identity session + vault unlock
	r.Group(func(r chi.Router) {
		r.Use(identity.RequireSession)
		r.Use(identity.RequireVaultUnlocked)
		r.Use(middleware.CSRF(trustedOrigins))
		r.Use(middleware.UsageMetering(rdb))

		r.Get("/projects/{projectID}/usage", usage.View)
		r.Post("/usage/drain", usage.Drain)

		r.Route("/secrets", func(r chi.Router) {
			r.Post("/", secrets.Create)
			r.Post("/bulk", secrets.BulkFetch)
			r.Get("/", secrets.List)
			r.Get("/{nameHash}", secrets.Get)
			r.Get("/{nameHash}/versions", secrets.Versions)
			r.Post("/{nameHash}/rollback", secrets.Rollback)
			r.Patch("/{nameHash}/metadata", secrets.PatchMetadata)
			r.Put("/{nameHash}", secrets.Update)
			r.Delete("/{nameHash}", secrets.Delete)
		})

		r.Route("/tokens", func(r chi.Router) {
			r.Post("/", tokens.Create)
			r.Get("/", tokens.List)
			r.Delete("/{tokenID}", tokens.Revoke)
			r.Delete("/{tokenID}/destroy", tokens.Destroy)
		})

		r.Route("/orgs", func(r chi.Router) {
			r.Get("/{orgID}/keypair", orgs.GetOrgKeypair)
			r.Post("/{orgID}/keypair", orgs.CreateOrgKeypair)
			r.Get("/{orgID}/key-grant", orgs.GetOrgKeyGrant)
			r.Get("/{orgID}/key-grants", orgs.ListOrgKeyGrants)
			r.Post("/{orgID}/key-grants", orgs.UpsertOrgKeyGrants)
		})

		r.Route("/projects", func(r chi.Router) {
			r.Post("/", projects.Create)
			r.Get("/", projects.List)
			r.Get("/{projectID}", projects.Get)
			r.Delete("/{projectID}", projects.Delete)
			r.Get("/{projectID}/stats", projects.GetStats)
			r.Get("/{projectID}/key-grant", projects.GetKeyGrant)
			r.Get("/{projectID}/key-grants", projects.ListKeyGrants)
			r.Post("/{projectID}/grants", projects.GrantAccess)
			r.Get("/{projectID}/crypto", projects.GetCrypto)
			r.Post("/{projectID}/rotation/start", projects.StartRotation)
			r.Post("/{projectID}/rotation/{rotationID}/stage", projects.StageRotation)
			r.Post("/{projectID}/rotation/{rotationID}/commit", projects.CommitRotation)
			r.Delete("/{projectID}/rotation/{rotationID}", projects.CancelRotation)
		})

		// Recovery — requires vault unlocked
		r.Post("/auth/recovery/trusted-contact", recovery.SetTrustedContact)
		r.Delete("/auth/recovery/trusted-contact", recovery.RemoveTrustedContact)
		r.Get("/auth/recovery/incoming-requests", recovery.GetIncomingRequests)
		r.Post("/auth/recovery/request/{id}/approve", recovery.ApproveRecovery)
		r.Post("/auth/recovery/request/{id}/complete", recovery.CompleteRecovery)

		r.Get("/audit-logs", auditH.List)
		r.Get("/audit-logs/export", auditH.Export)
		r.Post("/audit-logs/drain", auditH.Drain)

		r.Get("/preferences", prefs.Get)
		r.Put("/preferences", prefs.Update)
	})

	// SDK/CLI routes — authenticate via service token (machine access)
	r.Route("/sdk", func(r chi.Router) {
		r.Use(ta.Authenticate)

		r.Get("/whoami", tokens.Whoami)
		r.Post("/usage/ops", usage.RecordOps)

		// Vault material / unlock verification: developer (read_write)
		// tokens only — a leaked read-only CI token must not yield the
		// creator's salt + wrapped DEK/private key for offline PIN
		// brute-force. Handlers additionally check creator membership.
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireReadWrite)
			r.Get("/vault", projects.GetVaultMaterial)
			r.Post("/vault/verify", projects.VerifyVaultKey)
		})

		// Projects
		r.Get("/projects", projects.List)
		r.Post("/projects", projects.CreateForToken)
		r.Get("/projects/{projectID}", projects.Get)
		r.Get("/projects/{projectID}/crypto", projects.GetCrypto)
		r.Get("/projects/{projectID}/key-grant", projects.GetKeyGrantForToken)

		// Tokens — management requires a read_write developer token;
		// handlers attenuate it to its own project/environment.
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireReadWrite)
			r.Get("/tokens", tokens.List)
			r.Post("/tokens", tokens.CreateForToken)
			r.Delete("/tokens/{tokenID}", tokens.Revoke)
		})

		// Secrets — read operations (read or read_write tokens only;
		// granular write-only tokens must not read)
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireRead)
			r.Post("/secrets/bulk", secrets.BulkFetch)
			r.Get("/secrets", secrets.List)
			r.Get("/secrets/{nameHash}", secrets.Get)
			r.Get("/secrets/{nameHash}/versions", secrets.Versions)
		})

		// Secrets — write operations (granular permission checks)
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireWrite)

			r.Group(func(r chi.Router) {
				r.Use(middleware.RequireCreate)
				r.Post("/secrets", secrets.Create)
			})
			r.Group(func(r chi.Router) {
				r.Use(middleware.RequireUpdate)
				r.Put("/secrets/{nameHash}", secrets.Update)
				r.Patch("/secrets/{nameHash}/metadata", secrets.PatchMetadata)
				r.Post("/secrets/{nameHash}/rollback", secrets.Rollback)
			})
			r.Group(func(r chi.Router) {
				r.Use(middleware.RequireDelete)
				r.Delete("/secrets/{nameHash}", secrets.Delete)
			})
		})
	})
}
