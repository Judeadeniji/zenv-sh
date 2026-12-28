package handler

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	. "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"
	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/api/internal/middleware"
	"github.com/Judeadeniji/zenv-sh/api/internal/store/gen/zenv/public/model"
	"github.com/Judeadeniji/zenv-sh/api/internal/store/gen/zenv/public/table"
	"github.com/Judeadeniji/zenv-sh/api/internal/user_lookup"
)

// TokensHandler handles service token CRUD.
// Tokens are hashed before storage — the plaintext is shown exactly once at creation.
type TokensHandler struct {
	db *sql.DB
}

func NewTokensHandler(db *sql.DB) *TokensHandler {
	return &TokensHandler{db: db}
}

// validTokenEnvironment reports whether env is a known environment. Token
// scope is only meaningful if the environment is one the secrets handlers
// recognise, so reject anything else at creation time.
func validTokenEnvironment(env string) bool {
	switch model.Environment(env) {
	case model.Environment_Development, model.Environment_Staging, model.Environment_Production:
		return true
	}
	return false
}

// authorizeSessionProject verifies the session user is a member of the org
// that owns projectID, resolving the org server-side. It writes the error
// response (404 unknown project, 401/403 unauthorized) and returns false on
// failure.
func (h *TokensHandler) authorizeSessionProject(w http.ResponseWriter, r *http.Request, projectID uuid.UUID) bool {
	orgID, err := projectOrgID(r.Context(), h.db, projectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
			return false
		}
		slog.Error("tokens.authorize: resolve project org", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to resolve project"})
		return false
	}
	return requireOrgMember(w, r, h.db, orgID)
}

// tokenScope resolves a stored token's project and environment server-side.
// Returns sql.ErrNoRows when the token does not exist.
func (h *TokensHandler) tokenScope(r *http.Request, tokenID uuid.UUID) (uuid.UUID, model.Environment, error) {
	var projectID uuid.UUID
	var env model.Environment
	err := h.db.QueryRowContext(r.Context(),
		"SELECT project_id, environment FROM service_tokens WHERE id = $1 LIMIT 1",
		tokenID,
	).Scan(&projectID, &env)
	return projectID, env, err
}

// authorizeTokenCreatorMember verifies the service token's creator is
// still a member of the org that owns projectID. A removed member's
// retained developer token must not keep managing tokens, matching the
// creator-membership checks on minting, key-grant, and vault material.
func (h *TokensHandler) authorizeTokenCreatorMember(w http.ResponseWriter, r *http.Request, projectID uuid.UUID) bool {
	creatorID, err := tokenCreatorID(r)
	if err != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "token creator is not a member of this organization"})
		return false
	}
	orgID, err := projectOrgID(r.Context(), h.db, projectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
			return false
		}
		slog.Error("tokens.authorize: resolve project org", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to resolve project"})
		return false
	}
	member, err := isOrgMember(r.Context(), h.db, creatorID, orgID)
	if err != nil {
		slog.Error("tokens.authorize: membership check", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to verify membership"})
		return false
	}
	if !member {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "token creator is not a member of this organization"})
		return false
	}
	return true
}

// authorizeTokenTarget verifies the caller may manage (revoke/destroy/list)
// tokens belonging to targetProjectID/targetEnv.
//
// Service-token path: only a read_write developer token, attenuated to its
// own project and environment, whose creator is still an org member — a CI
// token can never revoke tokens outside its scope, read/granular tokens
// cannot manage tokens at all, and a removed creator's token loses access.
// Session path: the user must be a member of the project's org.
func (h *TokensHandler) authorizeTokenTarget(w http.ResponseWriter, r *http.Request, targetProjectID uuid.UUID, targetEnv model.Environment) bool {
	if info := middleware.GetTokenInfo(r.Context()); info != nil {
		if !info.CanManageTokens() {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "read_write permission required to manage tokens"})
			return false
		}
		if info.ProjectID != targetProjectID.String() || info.Environment != targetEnv {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "token not scoped to this project/environment"})
			return false
		}
		return h.authorizeTokenCreatorMember(w, r, targetProjectID)
	}
	return h.authorizeSessionProject(w, r, targetProjectID)
}

// --- Create ---

type CreateTokenRequest struct {
	ProjectID   string  `json:"project_id"`
	Name        string  `json:"name"`
	Environment string  `json:"environment"`                                                   // development | staging | production
	Permission  string  `json:"permission" enums:"read,create,update,delete,write,read_write"` // read | create | update | delete | write | read_write
	ExpiresAt   *string `json:"expires_at"`                                                    // optional RFC3339
}

type CreateTokenResponse struct {
	ID          string  `json:"id"`
	Token       string  `json:"token"` // shown exactly once — never stored
	Name        string  `json:"name"`
	ProjectID   string  `json:"project_id"`
	Environment string  `json:"environment"`
	Permission  string  `json:"permission"`
	ExpiresAt   *string `json:"expires_at,omitempty"`
	CreatedAt   string  `json:"created_at"`
}

// @Summary		Create service token
// @Description	Generate a scoped service token. Plaintext shown once, SHA-256 hashed before storage.
// @Tags			tokens
// @Accept			json
// @Produce		json
// @Param			body	body		CreateTokenRequest	true	"Token config"
// @Success		201		{object}	CreateTokenResponse
// @Failure		400		{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/tokens [post]
func (h *TokensHandler) Create(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "authentication required"})
		return
	}

	var req CreateTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if req.ProjectID == "" || req.Name == "" || req.Environment == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project_id, name, and environment are required"})
		return
	}

	if req.Permission == "" {
		req.Permission = "read"
	}
	switch req.Permission {
	case "read", "create", "update", "delete", "write", "read_write":
		// valid
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "permission must be one of: read, create, update, delete, write, read_write"})
		return
	}

	if !validTokenEnvironment(req.Environment) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "environment must be one of: development, staging, production"})
		return
	}

	projectID, err := uuid.Parse(req.ProjectID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid project_id"})
		return
	}

	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "invalid session"})
		return
	}

	// The caller must belong to the org that owns the target project.
	// Never trust the client-supplied project_id on its own.
	if !h.authorizeSessionProject(w, r, projectID) {
		return
	}

	// Generate token: ze_{env}_{random}
	tokenPlaintext, err := generateServiceToken(req.Environment)
	if err != nil {
		slog.Error("tokens.create: generate", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate token"})
		return
	}

	// Hash before storage — server never stores plaintext.
	tokenHash := hashToken(tokenPlaintext)

	// Parse optional expiry.
	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid expires_at — must be RFC3339"})
			return
		}
		if !t.After(time.Now().UTC()) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expires_at must be in the future"})
			return
		}
		expiresAt = &t
	}

	id := uuid.New()
	now := time.Now().UTC()

	insertStmt := table.ServiceTokens.INSERT(
		table.ServiceTokens.ID,
		table.ServiceTokens.ProjectID,
		table.ServiceTokens.Name,
		table.ServiceTokens.TokenHash,
		table.ServiceTokens.Environment,
		table.ServiceTokens.Permission,
		table.ServiceTokens.CreatedBy,
		table.ServiceTokens.CreatedAt,
	).VALUES(
		id, projectID, req.Name, tokenHash, req.Environment, req.Permission, userID, now,
	)

	// Add expiry if provided.
	if expiresAt != nil {
		insertStmt = table.ServiceTokens.INSERT(
			table.ServiceTokens.ID,
			table.ServiceTokens.ProjectID,
			table.ServiceTokens.Name,
			table.ServiceTokens.TokenHash,
			table.ServiceTokens.Environment,
			table.ServiceTokens.Permission,
			table.ServiceTokens.CreatedBy,
			table.ServiceTokens.ExpiresAt,
			table.ServiceTokens.CreatedAt,
		).VALUES(
			id, projectID, req.Name, tokenHash, req.Environment, req.Permission, userID, TimestampzT(*expiresAt), now,
		)
	}

	if _, err := insertStmt.Exec(h.db); err != nil {
		slog.Error("tokens.create: insert", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create token"})
		return
	}

	resp := CreateTokenResponse{
		ID:          id.String(),
		Token:       tokenPlaintext, // shown exactly once
		Name:        req.Name,
		ProjectID:   projectID.String(),
		Environment: req.Environment,
		Permission:  req.Permission,
		CreatedAt:   now.Format(time.RFC3339),
	}
	if req.ExpiresAt != nil {
		resp.ExpiresAt = req.ExpiresAt
	}

	writeJSON(w, http.StatusCreated, resp)
}

// --- Revoke ---

// @Summary		Revoke service token
// @Description	Marks a service token as revoked. Immediate effect.
// @Tags			tokens
// @Param			tokenID	path	string	true	"Token UUID"
// @Success		200
// @Failure		400	{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/tokens/{tokenID} [delete]
func (h *TokensHandler) Revoke(w http.ResponseWriter, r *http.Request) {
	tokenID, err := uuid.Parse(chi.URLParam(r, "tokenID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid token ID"})
		return
	}

	// Resolve the target token's scope server-side and authorize against it:
	// session users must be org members; service tokens must be read_write
	// and scoped to the same project/environment.
	targetProjectID, targetEnv, err := h.tokenScope(r, tokenID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "token not found or already revoked"})
			return
		}
		slog.Error("tokens.revoke: resolve token", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to revoke token"})
		return
	}
	if !h.authorizeTokenTarget(w, r, targetProjectID, targetEnv) {
		return
	}

	now := time.Now().UTC()

	updateStmt := table.ServiceTokens.UPDATE(
		table.ServiceTokens.RevokedAt,
	).SET(
		TimestampzT(now),
	).WHERE(
		table.ServiceTokens.ID.EQ(UUID(tokenID)).
			AND(table.ServiceTokens.RevokedAt.IS_NULL()),
	)

	result, err := updateStmt.Exec(h.db)
	if err != nil {
		slog.Error("tokens.revoke: exec", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to revoke token"})
		return
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "token not found or already revoked"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "revoked"})
}

// --- Destroy (hard delete) ---

// @Summary		Delete service token
// @Description	Permanently removes a service token from the database.
// @Tags			tokens
// @Param			tokenID	path	string	true	"Token UUID"
// @Success		200
// @Failure		400	{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/tokens/{tokenID}/destroy [delete]
func (h *TokensHandler) Destroy(w http.ResponseWriter, r *http.Request) {
	// Hard deletion is a dashboard/session operation; service tokens may
	// revoke within their scope but never destroy token records.
	if middleware.GetTokenInfo(r.Context()) != nil {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "service tokens cannot delete tokens"})
		return
	}

	tokenID, err := uuid.Parse(chi.URLParam(r, "tokenID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid token ID"})
		return
	}

	targetProjectID, _, err := h.tokenScope(r, tokenID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "token not found"})
			return
		}
		slog.Error("tokens.destroy: resolve token", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to delete token"})
		return
	}
	if !h.authorizeSessionProject(w, r, targetProjectID) {
		return
	}

	deleteStmt := table.ServiceTokens.DELETE().WHERE(
		table.ServiceTokens.ID.EQ(UUID(tokenID)),
	)

	result, err := deleteStmt.Exec(h.db)
	if err != nil {
		slog.Error("tokens.destroy: exec", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to delete token"})
		return
	}

	rows, _ := result.RowsAffected()
	if rows == 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "token not found"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

// --- List ---

type TokenListItem struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	ProjectID   string            `json:"project_id"`
	Environment model.Environment `json:"environment"`
	Permission  model.Permission  `json:"permission"`
	ExpiresAt   *string           `json:"expires_at,omitempty"`
	RevokedAt   *string           `json:"revoked_at,omitempty"`
	CreatedAt   string            `json:"created_at"`
}

type ListTokensResponse struct {
	Tokens []TokenListItem `json:"tokens"`
	Meta   Meta            `json:"meta"`
}

// @Summary		List service tokens
// @Description	List all tokens for a project. Never exposes token hash or plaintext.
// @Tags			tokens
// @Produce		json
// @Param			project_id	query		string	true	"Project ID"
// @Param			environment	query		string	false	"Filter by environment"
// @Param			page		query		int		false	"Page number"
// @Param			per_page	query		int		false	"Items per page"
// @Param			sort_by		query		string	false	"Sort by field"
// @Param			sort_dir	query		string	false	"Sort direction (asc/desc)"
// @Param			search		query		string	false	"Search by token name"
// @Param			status		query		string	false	"Filter by status: active, revoked, all"
// @Success		200			{object}	ListTokensResponse
// @Security		SessionAuth
// @Router			/tokens [get]
func (h *TokensHandler) List(w http.ResponseWriter, r *http.Request) {
	projectIDStr := r.URL.Query().Get("project_id")
	if projectIDStr == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project_id query param is required"})
		return
	}

	projectID, err := uuid.Parse(projectIDStr)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid project_id"})
		return
	}

	orgID, err := projectOrgID(r.Context(), h.db, projectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to resolve project"})
		return
	}
	if info := middleware.GetTokenInfo(r.Context()); info != nil {
		// Token listing is token management: read_write developer tokens
		// only, attenuated to their own project/environment.
		if !info.CanManageTokens() {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "read_write permission required to manage tokens"})
			return
		}
		if info.ProjectID != projectID.String() {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "token not scoped to this project"})
			return
		}
		if env := r.URL.Query().Get("environment"); env != "" && env != string(info.Environment) {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "token not scoped to this environment"})
			return
		}
		if !h.authorizeTokenCreatorMember(w, r, projectID) {
			return
		}
	} else if !requireOrgMember(w, r, h.db, orgID) {
		return
	}

	params := ParseListParams(r)
	status := r.URL.Query().Get("status")
	environment := r.URL.Query().Get("environment")
	if info := middleware.GetTokenInfo(r.Context()); info != nil {
		// A service token only ever sees tokens in its own environment.
		environment = string(info.Environment)
	}

	if environment != "" && !validTokenEnvironment(environment) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "environment must be one of: development, staging, production"})
		return
	}

	condition := table.ServiceTokens.ProjectID.EQ(UUID(projectID))

	if environment != "" {
		condition = condition.AND(table.ServiceTokens.Environment.EQ(NewEnumValue(environment)))
	}

	if params.Search != "" {
		condition = condition.AND(LOWER(table.ServiceTokens.Name).LIKE(String("%" + strings.ToLower(params.Search) + "%")))
	}

	switch status {
	case "active":
		condition = condition.AND(table.ServiceTokens.RevokedAt.IS_NULL())
	case "revoked":
		condition = condition.AND(table.ServiceTokens.RevokedAt.IS_NOT_NULL())
	}

	// Count total
	var countResult struct {
		Count int64 `alias:"count"`
	}
	countStmt := SELECT(COUNT(table.ServiceTokens.ID).AS("count")).
		FROM(table.ServiceTokens).
		WHERE(condition)
	if err := countStmt.Query(h.db, &countResult); err != nil {
		slog.Error("tokens.list: count", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list tokens"})
		return
	}

	// Sort mapping
	var orderBy OrderByClause
	switch params.SortBy {
	case "name":
		if params.SortDir == "asc" {
			orderBy = table.ServiceTokens.Name.ASC()
		} else {
			orderBy = table.ServiceTokens.Name.DESC()
		}
	case "environment":
		if params.SortDir == "asc" {
			orderBy = table.ServiceTokens.Environment.ASC()
		} else {
			orderBy = table.ServiceTokens.Environment.DESC()
		}
	default:
		if params.SortDir == "asc" {
			orderBy = table.ServiceTokens.CreatedAt.ASC()
		} else {
			orderBy = table.ServiceTokens.CreatedAt.DESC()
		}
	}

	var tokens []model.ServiceTokens
	stmt := SELECT(
		table.ServiceTokens.ID,
		table.ServiceTokens.Name,
		table.ServiceTokens.ProjectID,
		table.ServiceTokens.Environment,
		table.ServiceTokens.Permission,
		table.ServiceTokens.ExpiresAt,
		table.ServiceTokens.RevokedAt,
		table.ServiceTokens.CreatedAt,
	).FROM(table.ServiceTokens).
		WHERE(condition).
		ORDER_BY(orderBy).
		LIMIT(params.Limit()).
		OFFSET(params.Offset())

	if err := stmt.Query(h.db, &tokens); err != nil && !errors.Is(err, qrm.ErrNoRows) {
		slog.Error("tokens.list: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to list tokens"})
		return
	}

	result := make([]TokenListItem, 0, len(tokens))
	for _, t := range tokens {
		item := TokenListItem{
			ID:          t.ID.String(),
			Name:        t.Name,
			ProjectID:   t.ProjectID.String(),
			Environment: t.Environment,
			Permission:  t.Permission,
			CreatedAt:   t.CreatedAt.Format(time.RFC3339),
		}
		if t.ExpiresAt != nil {
			s := t.ExpiresAt.Format(time.RFC3339)
			item.ExpiresAt = &s
		}
		if t.RevokedAt != nil {
			s := t.RevokedAt.Format(time.RFC3339)
			item.RevokedAt = &s
		}
		result = append(result, item)
	}

	writeJSON(w, http.StatusOK, ListTokensResponse{
		Tokens: result,
		Meta:   NewMeta(int(countResult.Count), params.Page, params.PerPage),
	})
}

// --- SDK Token Create ---

// @Summary		Create service token (SDK)
// @Description	Issues a new service token on behalf of the **authenticated token's creator** (the `created_by` user from the parent token). Plaintext returned once, stored as a hash. Requires a `read_write` developer token; the child token is attenuated to the parent's project and environment and cannot outlive the parent.
// @Tags			sdk
// @Accept			json
// @Produce		json
// @Param			body	body		CreateTokenRequest	true	"project_id, name, environment; optional permission (read|read_write, default read) and expires_at (RFC3339)"
// @Success		201		{object}	CreateTokenResponse
// @Failure		400		{object}	ErrorResponse
// @Failure		401		{object}	ErrorResponse
// @Failure		500		{object}	ErrorResponse
// @Security		BearerAuth
// @Router			/sdk/tokens [post]
func (h *TokensHandler) CreateForToken(w http.ResponseWriter, r *http.Request) {
	userID, err := tokenCreatorID(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: err.Error()})
		return
	}

	// Minting tokens is a developer operation: only a read_write token may
	// do it, and only attenuated to its own scope (checked below). A
	// read-only or granular CI token must never be able to create tokens.
	info := middleware.GetTokenInfo(r.Context())
	if info == nil || !info.CanManageTokens() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "read_write permission required to create tokens"})
		return
	}

	var req CreateTokenRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
		return
	}

	if req.ProjectID == "" || req.Name == "" || req.Environment == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "project_id, name, and environment are required"})
		return
	}
	if req.Permission == "" {
		req.Permission = "read"
	}
	switch req.Permission {
	case "read", "create", "update", "delete", "write", "read_write":
		// valid
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "permission must be one of: read, create, update, delete, write, read_write"})
		return
	}

	if !validTokenEnvironment(req.Environment) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "environment must be one of: development, staging, production"})
		return
	}

	projectID, err := uuid.Parse(req.ProjectID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid project_id"})
		return
	}

	// Scope attenuation: the child token must stay inside the parent
	// token's project and environment. Permission needs no subset check
	// beyond the read_write gate above — every grantable permission is a
	// subset of read_write — but expiry is checked after parsing below.
	if info.ProjectID != projectID.String() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "token not scoped to this project"})
		return
	}
	if info.Environment != model.Environment(req.Environment) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "token not scoped to this environment"})
		return
	}

	// The creator must still be a member of the project's org; a token
	// whose creator was removed must not mint fresh credentials.
	orgID, err := projectOrgID(r.Context(), h.db, projectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
			return
		}
		slog.Error("tokens.create_for_token: resolve project org", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to resolve project"})
		return
	}
	member, err := isOrgMember(r.Context(), h.db, userID, orgID)
	if err != nil {
		slog.Error("tokens.create_for_token: membership check", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to verify membership"})
		return
	}
	if !member {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "token creator is not a member of this organization"})
		return
	}

	tokenPlaintext, err := generateServiceToken(req.Environment)
	if err != nil {
		slog.Error("tokens.create_for_token: generate", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to generate token"})
		return
	}

	tokenHash := hashToken(tokenPlaintext)

	var expiresAt *time.Time
	if req.ExpiresAt != nil {
		t, err := time.Parse(time.RFC3339, *req.ExpiresAt)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid expires_at — must be RFC3339"})
			return
		}
		if !t.After(time.Now().UTC()) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "expires_at must be in the future"})
			return
		}
		expiresAt = &t
	}

	// The child token must not outlive the parent token.
	if info.ExpiresAt != nil && (expiresAt == nil || expiresAt.After(*info.ExpiresAt)) {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "child token expiry must not exceed parent token expiry"})
		return
	}

	id := uuid.New()
	now := time.Now().UTC()

	insertStmt := table.ServiceTokens.INSERT(
		table.ServiceTokens.ID,
		table.ServiceTokens.ProjectID,
		table.ServiceTokens.Name,
		table.ServiceTokens.TokenHash,
		table.ServiceTokens.Environment,
		table.ServiceTokens.Permission,
		table.ServiceTokens.CreatedBy,
		table.ServiceTokens.CreatedAt,
	).VALUES(
		id, projectID, req.Name, tokenHash, req.Environment, req.Permission, userID, now,
	)

	if expiresAt != nil {
		insertStmt = table.ServiceTokens.INSERT(
			table.ServiceTokens.ID,
			table.ServiceTokens.ProjectID,
			table.ServiceTokens.Name,
			table.ServiceTokens.TokenHash,
			table.ServiceTokens.Environment,
			table.ServiceTokens.Permission,
			table.ServiceTokens.CreatedBy,
			table.ServiceTokens.ExpiresAt,
			table.ServiceTokens.CreatedAt,
		).VALUES(
			id, projectID, req.Name, tokenHash, req.Environment, req.Permission, userID, TimestampzT(*expiresAt), now,
		)
	}

	if _, err := insertStmt.Exec(h.db); err != nil {
		slog.Error("tokens.create_for_token: insert", "error", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "failed to create token"})
		return
	}

	resp := CreateTokenResponse{
		ID:          id.String(),
		Token:       tokenPlaintext,
		Name:        req.Name,
		ProjectID:   projectID.String(),
		Environment: req.Environment,
		Permission:  req.Permission,
		CreatedAt:   now.Format(time.RFC3339),
	}
	if req.ExpiresAt != nil {
		resp.ExpiresAt = req.ExpiresAt
	}

	writeJSON(w, http.StatusCreated, resp)
}

// --- Whoami ---

type WhoamiResponse struct {
	UserName         string            `json:"user_name,omitempty"`
	UserEmail        string            `json:"user_email,omitempty"`
	TokenName        string            `json:"token_name"`
	ProjectName      string            `json:"project_name"`
	ProjectID        string            `json:"project_id"`
	OrganizationID   string            `json:"organization_id,omitempty"`
	OrganizationName string            `json:"organization_name,omitempty"`
	Environment      model.Environment `json:"environment"`
	Permission       model.Permission  `json:"permission"`
}

// Whoami returns identity and scope information for the authenticated service token.
//
//	@Summary		Token identity
//	@Description	Returns the token name, human-readable creator (when available), project and organization names, environment, and permission for the **Bearer** service token used on this request.
//	@Tags			sdk
//	@Produce		json
//	@Success		200	{object}	WhoamiResponse
//	@Failure		401	{object}	ErrorResponse
//	@Failure		500	{object}	ErrorResponse
//	@Security		BearerAuth
//	@Router			/sdk/whoami [get]
func (h *TokensHandler) Whoami(w http.ResponseWriter, r *http.Request) {
	info := middleware.GetTokenInfo(r.Context())
	if info == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}

	tokenID, err := uuid.Parse(info.TokenID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid token context"})
		return
	}
	projectID, err := uuid.Parse(info.ProjectID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid token context"})
		return
	}

	resp := WhoamiResponse{
		ProjectID:   info.ProjectID,
		Environment: info.Environment,
		Permission:  info.Permission,
	}

	// Token name
	var token model.ServiceTokens
	tokenStmt := SELECT(
		table.ServiceTokens.Name,
	).FROM(table.ServiceTokens).WHERE(
		table.ServiceTokens.ID.EQ(UUID(tokenID)),
	)
	if err := tokenStmt.Query(h.db, &token); err == nil {
		resp.TokenName = token.Name
	}

	// Creator identity
	if info.CreatedBy != "" {
		creatorID, _ := uuid.Parse(info.CreatedBy)
		if n, em, ok, err := user_lookup.ByID(r.Context(), h.db, creatorID); err == nil && ok {
			resp.UserName = n
			resp.UserEmail = em
		}
	}

	// Project name + org
	var project struct {
		model.Projects
		OrgName string
	}
	projectStmt := SELECT(
		table.Projects.Name,
		table.Projects.OrganizationID,
		table.Organizations.Name.AS("org_name"),
	).FROM(
		table.Projects.INNER_JOIN(table.Organizations, table.Organizations.ID.EQ(table.Projects.OrganizationID)),
	).WHERE(
		table.Projects.ID.EQ(UUID(projectID)),
	)
	if err := projectStmt.Query(h.db, &project); err == nil {
		resp.ProjectName = project.Name
		resp.OrganizationID = project.OrganizationID.String()
		resp.OrganizationName = project.OrgName
	}

	writeJSON(w, http.StatusOK, resp)
}

// --- Token generation and hashing ---

// generateServiceToken creates a token like "ze_dev_a3f9b2c8e1d4..."
func generateServiceToken(env string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("token: rand: %w", err)
	}
	return fmt.Sprintf("ze_%s_%s", env, hex.EncodeToString(b)), nil
}

// hashToken returns SHA-256 of the plaintext token for storage.
func hashToken(plaintext string) []byte {
	h := sha256.Sum256([]byte(plaintext))
	return h[:]
}
