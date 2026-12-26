package handler

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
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

// ProjectsHandler handles project CRUD and project crypto endpoints.
type ProjectsHandler struct {
	db *sql.DB
}

func NewProjectsHandler(db *sql.DB) *ProjectsHandler {
	return &ProjectsHandler{db: db}
}

// getProjectOrgID resolves the organization_id for a project.
func (h *ProjectsHandler) getProjectOrgID(projectID uuid.UUID) (uuid.UUID, error) {
	var orgID uuid.UUID
	err := h.db.QueryRowContext(context.Background(),
		"SELECT organization_id FROM projects WHERE id = $1 LIMIT 1",
		projectID,
	).Scan(&orgID)
	if err != nil {
		if err == sql.ErrNoRows {
			return uuid.Nil, fmt.Errorf("project not found")
		}
		return uuid.Nil, err
	}
	return orgID, nil
}

// getOrgMemberRole returns the member's role in the org, or "" if not a member.
// The identity_id in members matches the Better Auth user ID.
func (h *ProjectsHandler) getOrgMemberRole(identityUserID uuid.UUID, orgID uuid.UUID) (string, error) {
	var role string
	err := h.db.QueryRowContext(context.Background(),
		"SELECT m.role FROM members m WHERE m.user_id = $1 AND m.organization_id = $2 LIMIT 1",
		identityUserID, orgID,
	).Scan(&role)
	if err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	return role, nil
}

// canGrantAccess returns true if the user (Better Auth identity user ID) can
// manage key grants for a project: owner or admin of the owning org.
func (h *ProjectsHandler) canGrantAccess(identityUserID uuid.UUID, orgID uuid.UUID) (bool, error) {
	role, err := h.getOrgMemberRole(identityUserID, orgID)
	if err != nil {
		return false, err
	}
	return role == "owner" || role == "admin", nil
}

// --- Create Project ---

type CreateProjectRequest struct {
	OrganizationID         string `json:"organization_id"`
	Name                   string `json:"name"`
	ProjectSalt            string `json:"project_salt"`              // base64 — generated client-side
	WrappedProjectDEK      string `json:"wrapped_project_dek"`       // base64 — Project DEK wrapped with Project KEK
	WrappedProjectVaultKey string `json:"wrapped_project_vault_key"` // base64 — Project Vault Key wrapped with user's public key
}

type ProjectResponse struct {
	ID             string `json:"id"`
	OrganizationID string `json:"organization_id"`
	Name           string `json:"name"`
	CreatedAt      string `json:"created_at"`
}

// @Summary		Create project
// @Description	Create a project with client-generated crypto material. Project Vault Key shown once at creation, never stored on server.
// @Tags			projects
// @Accept			json
// @Produce		json
// @Param			body	body		CreateProjectRequest	true	"Project config + crypto material"
// @Success		201		{object}	ProjectResponse
// @Failure		400		{object}	ErrorResponse
// @Failure		409		{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/projects [post]
func (h *ProjectsHandler) Create(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}

	var req CreateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	if req.OrganizationID == "" || req.Name == "" || req.ProjectSalt == "" || req.WrappedProjectDEK == "" || req.WrappedProjectVaultKey == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "all fields are required"})
		return
	}

	orgID, err := uuid.Parse(req.OrganizationID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization_id"})
		return
	}
	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}

	projectSalt, err := base64.StdEncoding.DecodeString(req.ProjectSalt)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in project_salt"})
		return
	}
	wrappedProjectDEK, err := base64.StdEncoding.DecodeString(req.WrappedProjectDEK)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in wrapped_project_dek"})
		return
	}
	wrappedProjectVaultKey, err := base64.StdEncoding.DecodeString(req.WrappedProjectVaultKey)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in wrapped_project_vault_key"})
		return
	}

	// Use a transaction — project + vault key + grant must all succeed together.
	tx, err := h.db.Begin()
	if err != nil {
		slog.Error("create project: begin tx", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	defer tx.Rollback()

	projectID := uuid.New()
	now := time.Now().UTC()

	// 1. Insert project
	insertProject := table.Projects.INSERT(
		table.Projects.ID,
		table.Projects.OrganizationID,
		table.Projects.Name,
		table.Projects.CreatedAt,
	).VALUES(projectID, orgID, req.Name, now)

	_, err = insertProject.Exec(tx)
	if err != nil {
		// Check for unique constraint violation
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: "project name already exists in this organization"})
		return
	}

	// 2. Insert project vault key
	insertVaultKey := table.ProjectVaultKeys.INSERT(
		table.ProjectVaultKeys.ID,
		table.ProjectVaultKeys.ProjectID,
		table.ProjectVaultKeys.ProjectSalt,
		table.ProjectVaultKeys.WrappedProjectDek,
		table.ProjectVaultKeys.CreatedAt,
	).VALUES(uuid.New(), projectID, projectSalt, wrappedProjectDEK, now)

	_, err = insertVaultKey.Exec(tx)
	if err != nil {
		slog.Error("create project: insert vault key", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to create project crypto"})
		return
	}

	// 3. Insert org-scoped key grant for the creating user
	if err = upsertProjectKeyGrant(r.Context(), tx, projectID, orgID, userID, wrappedProjectVaultKey); err != nil {
		slog.Error("create project: upsert key grant", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to create key grant"})
		return
	}

	if err := tx.Commit(); err != nil {
		slog.Error("create project: commit", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to commit"})
		return
	}

	writeJSON(w, http.StatusCreated, ProjectResponse{
		ID:             projectID.String(),
		OrganizationID: orgID.String(),
		Name:           req.Name,
		CreatedAt:      now.Format(time.RFC3339),
	})
}

// --- List Projects ---

type ListProjectsResponse struct {
	Projects []ProjectResponse `json:"projects"`
	Meta     Meta              `json:"meta"`
}

// @Summary		List projects
// @Description	List all projects in an organization.
// @Tags			projects
// @Produce		json
// @Param			organization_id	query		string	true	"Organization ID"
// @Param			page			query		int		false	"Page number"
// @Param			per_page		query		int		false	"Items per page"
// @Param			sort_by			query		string	false	"Sort by field"
// @Param			sort_dir		query		string	false	"Sort direction (asc/desc)"
// @Param			search			query		string	false	"Search by project name"
// @Success		200				{object}	ListProjectsResponse
// @Security		SessionAuth
// @Router			/projects [get]
func (h *ProjectsHandler) List(w http.ResponseWriter, r *http.Request) {
	orgIDStr := r.URL.Query().Get("organization_id")
	if orgIDStr == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "organization_id query param is required"})
		return
	}

	orgID, err := uuid.Parse(orgIDStr)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization_id"})
		return
	}

	params := ParseListParams(r)

	condition := table.Projects.OrganizationID.EQ(UUID(orgID))
	if params.Search != "" {
		condition = condition.AND(LOWER(table.Projects.Name).LIKE(String("%" + strings.ToLower(params.Search) + "%")))
	}

	var countResult struct {
		Count int64 `alias:"count"`
	}
	countStmt := SELECT(COUNT(table.Projects.ID).AS("count")).
		FROM(table.Projects).
		WHERE(condition)
	_ = countStmt.Query(h.db, &countResult)

	var orderBy OrderByClause
	switch params.SortBy {
	case "name":
		if params.SortDir == "asc" {
			orderBy = table.Projects.Name.ASC()
		} else {
			orderBy = table.Projects.Name.DESC()
		}
	default: // "created_at"
		if params.SortDir == "asc" {
			orderBy = table.Projects.CreatedAt.ASC()
		} else {
			orderBy = table.Projects.CreatedAt.DESC()
		}
	}

	var projects []model.Projects
	stmt := SELECT(
		table.Projects.ID,
		table.Projects.OrganizationID,
		table.Projects.Name,
		table.Projects.CreatedAt,
	).FROM(table.Projects).
		WHERE(condition).
		ORDER_BY(orderBy).
		LIMIT(params.Limit()).
		OFFSET(params.Offset())

	err = stmt.Query(h.db, &projects)
	if err != nil && !errors.Is(err, qrm.ErrNoRows) {
		slog.Error("projects.list: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to list projects"})
		return
	}

	resp := ListProjectsResponse{
		Projects: make([]ProjectResponse, 0, len(projects)),
		Meta:     NewMeta(int(countResult.Count), params.Page, params.PerPage),
	}
	for _, p := range projects {
		resp.Projects = append(resp.Projects, ProjectResponse{
			ID:             p.ID.String(),
			OrganizationID: p.OrganizationID.String(),
			Name:           p.Name,
			CreatedAt:      p.CreatedAt.Format(time.RFC3339),
		})
	}

	writeJSON(w, http.StatusOK, resp)
}

// --- Get Project ---

// @Summary		Get project
// @Description	Get a single project by ID.
// @Tags			projects
// @Produce		json
// @Param			projectID	path		string	true	"Project UUID"
// @Success		200			{object}	ProjectResponse
// @Failure		404			{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/projects/{projectID} [get]
func (h *ProjectsHandler) Get(w http.ResponseWriter, r *http.Request) {
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	var project model.Projects
	stmt := SELECT(
		table.Projects.ID,
		table.Projects.OrganizationID,
		table.Projects.Name,
		table.Projects.CreatedAt,
	).FROM(table.Projects).WHERE(table.Projects.ID.EQ(UUID(projectID)))

	err = stmt.Query(h.db, &project)
	if err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "project not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to get project"})
		return
	}

	writeJSON(w, http.StatusOK, ProjectResponse{
		ID:             project.ID.String(),
		OrganizationID: project.OrganizationID.String(),
		Name:           project.Name,
		CreatedAt:      project.CreatedAt.Format(time.RFC3339),
	})
}

// --- Delete Project ---

// @Summary		Delete project
// @Description	Delete a project and all associated data (secrets, tokens, key grants).
// @Tags			projects
// @Produce		json
// @Param			projectID	path		string	true	"Project UUID"
// @Success		200			{object}	map[string]string
// @Failure		404			{object}	ErrorResponse
// @Failure		500			{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/projects/{projectID} [delete]
func (h *ProjectsHandler) Delete(w http.ResponseWriter, r *http.Request) {
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	var project model.Projects
	checkStmt := SELECT(table.Projects.ID).FROM(table.Projects).WHERE(table.Projects.ID.EQ(UUID(projectID)))
	if err := checkStmt.Query(h.db, &project); err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "project not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to check project"})
		return
	}

	deleteStmt := table.Projects.DELETE().WHERE(table.Projects.ID.EQ(UUID(projectID)))
	if _, err = deleteStmt.Exec(h.db); err != nil {
		slog.Error("delete project", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to delete project"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"deleted": projectID.String()})
}

// --- Rotation: Two-Phase Commit Re-encryption ---

type StartRotationRequest struct {
	TotalItems int `json:"total_items"`
}

type StartRotationResponse struct {
	RotationID string `json:"rotation_id"`
	Status     string `json:"status"`
}

// StartRotation initiates a DEK rotation for a project.
//
//	@Summary		Start DEK rotation
//	@Description	Initiates a two-phase DEK rotation. Returns a rotation_id for staging and committing.
//	@Tags			rotation
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string					true	"Project UUID"
//	@Param			body		body		StartRotationRequest	true	"Rotation parameters"
//	@Success		201			{object}	StartRotationResponse
//	@Failure		400			{object}	ErrorResponse
//	@Failure		409			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/projects/{projectID}/rotation/start [post]
func (h *ProjectsHandler) StartRotation(w http.ResponseWriter, r *http.Request) {
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	sess := middleware.GetSession(r.Context())
	if sess == nil || sess.UserID == "" {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}

	var req StartRotationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.TotalItems <= 0 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "total_items is required and must be positive"})
		return
	}

	// Check no active rotation exists for this project.
	var countResult struct {
		Count int64 `alias:"count"`
	}
	if err := SELECT(COUNT(table.ProjectRotations.ID).AS("count")).
		FROM(table.ProjectRotations).
		WHERE(
			table.ProjectRotations.ProjectID.EQ(UUID(projectID)).
				AND(table.ProjectRotations.Status.IN(
					String(string(model.RotationStatus_Staging)),
					String(string(model.RotationStatus_Committing)),
				)),
		).
		QueryContext(r.Context(), h.db, &countResult); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to check rotations"})
		return
	}
	if countResult.Count > 0 {
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: "a rotation is already in progress for this project"})
		return
	}

	rotationID := uuid.New()
	initiator, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}

	if _, err := table.ProjectRotations.INSERT(
		table.ProjectRotations.ProjectID,
		table.ProjectRotations.RotationID,
		table.ProjectRotations.TotalItems,
		table.ProjectRotations.InitiatedBy,
	).VALUES(
		projectID,
		rotationID,
		Int32(int32(req.TotalItems)),
		initiator,
	).ExecContext(r.Context(), h.db); err != nil {
		slog.Error("start rotation: insert", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to start rotation"})
		return
	}

	writeJSON(w, http.StatusCreated, StartRotationResponse{
		RotationID: rotationID.String(),
		Status:     "staging",
	})
}

type StageItem struct {
	VaultItemID   string `json:"vault_item_id"`
	NewCiphertext string `json:"new_ciphertext"` // base64
	NewNonce      string `json:"new_nonce"`      // base64
}

type StageRequest struct {
	Items []StageItem `json:"items"`
}

type StageResponse struct {
	Staged      int `json:"staged"`
	TotalStaged int `json:"total_staged"`
	Total       int `json:"total"`
}

// StageRotation stages a batch of re-encrypted items (Phase 1).
//
//	@Summary		Stage re-encrypted items
//	@Description	Uploads a batch of re-encrypted ciphertexts to the staging table. Call repeatedly until all items are staged.
//	@Tags			rotation
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string			true	"Project UUID"
//	@Param			rotationID	path		string			true	"Rotation UUID"
//	@Param			body		body		StageRequest	true	"Batch of re-encrypted items"
//	@Success		200			{object}	StageResponse
//	@Failure		400			{object}	ErrorResponse
//	@Failure		404			{object}	ErrorResponse
//	@Failure		409			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/projects/{projectID}/rotation/{rotationID}/stage [post]
func (h *ProjectsHandler) StageRotation(w http.ResponseWriter, r *http.Request) {
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}
	rotationID, err := uuid.Parse(chi.URLParam(r, "rotationID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid rotation ID"})
		return
	}

	var req StageRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Items) == 0 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "items array is required"})
		return
	}

	// Verify rotation exists and is in staging state.
	var pr model.ProjectRotations
	if err := SELECT(
		table.ProjectRotations.Status,
		table.ProjectRotations.TotalItems,
	).FROM(table.ProjectRotations).WHERE(
		table.ProjectRotations.RotationID.EQ(UUID(rotationID)).
			AND(table.ProjectRotations.ProjectID.EQ(UUID(projectID))),
	).QueryContext(r.Context(), h.db, &pr); err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "rotation not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to load rotation"})
		return
	}
	if pr.Status != model.RotationStatus_Staging {
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: "rotation is not in staging state"})
		return
	}

	// Bulk insert staged items.
	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to begin transaction"})
		return
	}
	defer tx.Rollback()

	for _, item := range req.Items {
		itemID, err := uuid.Parse(item.VaultItemID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid vault_item_id: " + item.VaultItemID})
			return
		}
		ct, err := base64.StdEncoding.DecodeString(item.NewCiphertext)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 ciphertext"})
			return
		}
		nonce, err := base64.StdEncoding.DecodeString(item.NewNonce)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 nonce"})
			return
		}

		_, err = table.VaultItemRotations.INSERT(
			table.VaultItemRotations.ProjectID,
			table.VaultItemRotations.RotationID,
			table.VaultItemRotations.VaultItemID,
			table.VaultItemRotations.NewCiphertext,
			table.VaultItemRotations.NewNonce,
		).VALUES(
			projectID,
			rotationID,
			itemID,
			ct,
			nonce,
		).ExecContext(r.Context(), tx)
		if err != nil {
			slog.Error("stage rotation: insert item", "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to stage item"})
			return
		}
	}

	// Update staged count.
	var stagedResult struct {
		StagedItems int32 `alias:"project_rotations.staged_items"`
	}
	if err := table.ProjectRotations.UPDATE(
		table.ProjectRotations.StagedItems,
	).SET(
		table.ProjectRotations.StagedItems.ADD(Int32(int32(len(req.Items)))),
	).WHERE(
		table.ProjectRotations.RotationID.EQ(UUID(rotationID)),
	).RETURNING(
		table.ProjectRotations.StagedItems,
	).QueryContext(r.Context(), tx, &stagedResult); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update staged count"})
		return
	}
	totalStaged := int(stagedResult.StagedItems)

	if err := tx.Commit(); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to commit staging"})
		return
	}

	writeJSON(w, http.StatusOK, StageResponse{
		Staged:      len(req.Items),
		TotalStaged: totalStaged,
		Total:       int(pr.TotalItems),
	})
}

type CommitRotationRequest struct {
	NewWrappedProjectDEK string `json:"new_wrapped_project_dek"` // base64
	NewProjectSalt       string `json:"new_project_salt"`        // base64
	NewKeyGrants         []struct {
		UserID                 string `json:"user_id"`
		WrappedProjectVaultKey string `json:"wrapped_project_vault_key"` // base64
	} `json:"new_key_grants"`
}

// CommitRotation atomically applies all staged re-encrypted items (Phase 2).
//
//	@Summary		Commit DEK rotation
//	@Description	Atomically applies all staged ciphertexts, updates the wrapped DEK and key grants. All-or-nothing via Postgres transaction.
//	@Tags			rotation
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string					true	"Project UUID"
//	@Param			rotationID	path		string					true	"Rotation UUID"
//	@Param			body		body		CommitRotationRequest	true	"New wrapped DEK, salt, and key grants"
//	@Success		200			{object}	map[string]string
//	@Failure		400			{object}	ErrorResponse
//	@Failure		409			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/projects/{projectID}/rotation/{rotationID}/commit [post]
func (h *ProjectsHandler) CommitRotation(w http.ResponseWriter, r *http.Request) {
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}
	rotationID, err := uuid.Parse(chi.URLParam(r, "rotationID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid rotation ID"})
		return
	}

	var req CommitRotationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	newWrappedDEK, err := base64.StdEncoding.DecodeString(req.NewWrappedProjectDEK)
	if err != nil || len(newWrappedDEK) == 0 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid new_wrapped_project_dek"})
		return
	}
	newSalt, err := base64.StdEncoding.DecodeString(req.NewProjectSalt)
	if err != nil || len(newSalt) == 0 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid new_project_salt"})
		return
	}

	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to begin transaction"})
		return
	}
	defer tx.Rollback()

	// 1. Set rotation status to committing.
	var updatedRotation model.ProjectRotations
	if err = table.ProjectRotations.UPDATE(
		table.ProjectRotations.Status,
	).SET(
		String(string(model.RotationStatus_Committing)),
	).WHERE(
		table.ProjectRotations.RotationID.EQ(UUID(rotationID)).
			AND(table.ProjectRotations.Status.EQ(String(string(model.RotationStatus_Staging)))),
	).RETURNING(
		table.ProjectRotations.Status,
	).QueryContext(r.Context(), tx, &updatedRotation); err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusConflict, ErrorResponse{Error: "rotation not in staging state"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to advance rotation"})
		return
	}

	// 2. Apply staged ciphertexts to vault_items.
	stg := table.VaultItemRotations.AS("stg")
	now := time.Now().UTC()
	if _, err = table.VaultItems.UPDATE(
		table.VaultItems.Ciphertext,
		table.VaultItems.Nonce,
		table.VaultItems.DekVersion,
		table.VaultItems.Version,
		table.VaultItems.UpdatedAt,
	).SET(
		stg.NewCiphertext,
		stg.NewNonce,
		table.VaultItems.DekVersion.ADD(Int32(1)),
		table.VaultItems.Version.ADD(Int32(1)),
		TimestampzT(now),
	).FROM(stg).WHERE(
		stg.RotationID.EQ(UUID(rotationID)).AND(table.VaultItems.ID.EQ(stg.VaultItemID)),
	).ExecContext(r.Context(), tx); err != nil {
		slog.Error("commit rotation: update items", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to apply rotation"})
		return
	}

	// 3. Update project vault keys.
	if _, err = table.ProjectVaultKeys.UPDATE(
		table.ProjectVaultKeys.WrappedProjectDek,
		table.ProjectVaultKeys.ProjectSalt,
		table.ProjectVaultKeys.DekVersion,
	).SET(
		newWrappedDEK,
		newSalt,
		table.ProjectVaultKeys.DekVersion.ADD(Int32(1)),
	).WHERE(
		table.ProjectVaultKeys.ProjectID.EQ(UUID(projectID)),
	).ExecContext(r.Context(), tx); err != nil {
		slog.Error("commit rotation: update vault keys", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update vault keys"})
		return
	}

	// 4. Upsert key grants — INSERT new members, UPDATE existing ones.
	for _, grant := range req.NewKeyGrants {
		grantUserID, err := uuid.Parse(grant.UserID)
		if err != nil {
			continue
		}
		wrappedKey, err := base64.StdEncoding.DecodeString(grant.WrappedProjectVaultKey)
		if err != nil {
			continue
		}
		if err = upsertProjectKeyGrant(r.Context(), tx, projectID, uuid.Nil, grantUserID, wrappedKey); err != nil {
			slog.Error("commit rotation: upsert grant", "user_id", grantUserID, "error", err)
		}
	}

	// 5. Clean up staging rows.
	if _, err = table.VaultItemRotations.DELETE().WHERE(
		table.VaultItemRotations.RotationID.EQ(UUID(rotationID)),
	).ExecContext(r.Context(), tx); err != nil {
		slog.Error("commit rotation: cleanup staging", "error", err)
	}

	// 6. Mark rotation complete.
	if _, err = table.ProjectRotations.UPDATE(
		table.ProjectRotations.Status,
		table.ProjectRotations.CompletedAt,
	).SET(
		String(string(model.RotationStatus_Complete)),
		TimestampzT(now),
	).WHERE(
		table.ProjectRotations.RotationID.EQ(UUID(rotationID)),
	).ExecContext(r.Context(), tx); err != nil {
		slog.Error("commit rotation: mark complete", "error", err)
	}

	if err := tx.Commit(); err != nil {
		slog.Error("commit rotation: commit tx", "error", err)
		if _, ferr := table.ProjectRotations.UPDATE(
			table.ProjectRotations.Status,
		).SET(
			String(string(model.RotationStatus_Failed)),
		).WHERE(
			table.ProjectRotations.RotationID.EQ(UUID(rotationID)),
		).ExecContext(r.Context(), h.db); ferr != nil {
			slog.Error("commit rotation: mark failed", "error", ferr)
		}
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to commit rotation"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "complete", "rotation_id": rotationID.String()})
}

// CancelRotation cleans up a staging or failed rotation.
//
//	@Summary		Cancel rotation
//	@Description	Deletes staging rows and the rotation record. Only works for rotations in 'staging' or 'failed' state.
//	@Tags			rotation
//	@Produce		json
//	@Param			projectID	path		string	true	"Project UUID"
//	@Param			rotationID	path		string	true	"Rotation UUID"
//	@Success		200			{object}	map[string]string
//	@Failure		400			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/projects/{projectID}/rotation/{rotationID} [delete]
func (h *ProjectsHandler) CancelRotation(w http.ResponseWriter, r *http.Request) {
	rotationID, err := uuid.Parse(chi.URLParam(r, "rotationID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid rotation ID"})
		return
	}

	if _, err := table.ProjectRotations.DELETE().WHERE(
		table.ProjectRotations.RotationID.EQ(UUID(rotationID)).
			AND(table.ProjectRotations.Status.IN(
				String(string(model.RotationStatus_Staging)),
				String(string(model.RotationStatus_Failed)),
			)),
	).ExecContext(r.Context(), h.db); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to cancel rotation"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"cancelled": rotationID.String()})
}

// --- SDK Project Create ---

// @Summary		Create project (SDK)
// @Description	Creates a project as the **service token creator** (Better Auth user resolved from the token's `created_by`). Inserts the project, initial `project_vault_keys` row, and a `project_key_grants` row for that user. Payload matches dashboard create: organization, display name, base64 project salt, wrapped project DEK, and wrapped project vault key for the creator.
// @Tags			sdk
// @Accept			json
// @Produce		json
// @Param			body	body		CreateProjectRequest	true	"organization_id, name, project_salt, wrapped_project_dek, wrapped_project_vault_key (all base64 where applicable)"
// @Success		201		{object}	ProjectResponse
// @Failure		400		{object}	ErrorResponse
// @Failure		401		{object}	ErrorResponse
// @Failure		409		{object}	ErrorResponse	"Project name already exists in organization"
// @Failure		500		{object}	ErrorResponse
// @Security		BearerAuth
// @Router			/sdk/projects [post]
func (h *ProjectsHandler) CreateForToken(w http.ResponseWriter, r *http.Request) {
	userID, err := tokenCreatorID(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: err.Error()})
		return
	}

	var req CreateProjectRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	if req.OrganizationID == "" || req.Name == "" || req.ProjectSalt == "" || req.WrappedProjectDEK == "" || req.WrappedProjectVaultKey == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "all fields are required"})
		return
	}

	orgID, err := uuid.Parse(req.OrganizationID)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization_id"})
		return
	}

	projectSalt, err := base64.StdEncoding.DecodeString(req.ProjectSalt)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in project_salt"})
		return
	}
	wrappedProjectDEK, err := base64.StdEncoding.DecodeString(req.WrappedProjectDEK)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in wrapped_project_dek"})
		return
	}
	wrappedProjectVaultKey, err := base64.StdEncoding.DecodeString(req.WrappedProjectVaultKey)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in wrapped_project_vault_key"})
		return
	}

	tx, err := h.db.Begin()
	if err != nil {
		slog.Error("create project for token: begin tx", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	defer tx.Rollback()

	projectID := uuid.New()
	now := time.Now().UTC()

	insertProject := table.Projects.INSERT(
		table.Projects.ID,
		table.Projects.OrganizationID,
		table.Projects.Name,
		table.Projects.CreatedAt,
	).VALUES(projectID, orgID, req.Name, now)

	if _, err = insertProject.Exec(tx); err != nil {
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: "project name already exists in this organization"})
		return
	}

	insertVaultKey := table.ProjectVaultKeys.INSERT(
		table.ProjectVaultKeys.ID,
		table.ProjectVaultKeys.ProjectID,
		table.ProjectVaultKeys.ProjectSalt,
		table.ProjectVaultKeys.WrappedProjectDek,
		table.ProjectVaultKeys.CreatedAt,
	).VALUES(uuid.New(), projectID, projectSalt, wrappedProjectDEK, now)

	if _, err = insertVaultKey.Exec(tx); err != nil {
		slog.Error("create project for token: insert vault key", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to create project crypto"})
		return
	}

	// Insert org-scoped key grant for this project
	if err = upsertProjectKeyGrant(r.Context(), tx, projectID, orgID, userID, wrappedProjectVaultKey); err != nil {
		slog.Error("create project for token: upsert key grant", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to create key grant"})
		return
	}

	if err := tx.Commit(); err != nil {
		slog.Error("create project for token: commit", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to commit"})
		return
	}

	writeJSON(w, http.StatusCreated, ProjectResponse{
		ID:             projectID.String(),
		OrganizationID: orgID.String(),
		Name:           req.Name,
		CreatedAt:      now.Format(time.RFC3339),
	})
}

// --- Project Crypto (SDK machine access) ---

type ProjectCryptoResponse struct {
	ProjectSalt       string             `json:"project_salt"`             // base64
	WrappedProjectDEK string             `json:"wrapped_project_dek"`      // base64
	VaultKeyType      model.VaultKeyType `json:"vault_key_type,omitempty"` // "pin" or "passphrase"
}

// @Summary		Get project crypto
// @Description	Returns project salt and wrapped Project DEK. SDK uses this to derive Project KEK and unwrap DEK.
// @Tags			projects
// @Produce		json
// @Param			projectID	path		string	true	"Project UUID"
// @Success		200			{object}	ProjectCryptoResponse
// @Failure		404			{object}	ErrorResponse
// @Security		BearerAuth
// @Router			/projects/{projectID}/crypto [get]
// @Router			/sdk/projects/{projectID}/crypto [get]
func (h *ProjectsHandler) GetCrypto(w http.ResponseWriter, r *http.Request) {
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	var vk model.ProjectVaultKeys
	stmt := SELECT(
		table.ProjectVaultKeys.ProjectSalt,
		table.ProjectVaultKeys.WrappedProjectDek,
	).FROM(table.ProjectVaultKeys).WHERE(
		table.ProjectVaultKeys.ProjectID.EQ(UUID(projectID)),
	)

	err = stmt.Query(h.db, &vk)
	if err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "project crypto not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to get project crypto"})
		return
	}

	resp := ProjectCryptoResponse{
		ProjectSalt:       base64.StdEncoding.EncodeToString(vk.ProjectSalt),
		WrappedProjectDEK: base64.StdEncoding.EncodeToString(vk.WrappedProjectDek),
	}

	// Resolve vault key type from token creator
	info := middleware.GetTokenInfo(r.Context())
	if info != nil && info.CreatedBy != "" {
		creatorID, _ := uuid.Parse(info.CreatedBy)
		var user model.Identities
		userStmt := SELECT(table.Identities.VaultKeyType).FROM(table.Identities).WHERE(
			table.Identities.IdentityID.EQ(UUID(creatorID)),
		)
		if err := userStmt.Query(h.db, &user); err == nil {
			resp.VaultKeyType = user.VaultKeyType
		}
	}

	writeJSON(w, http.StatusOK, resp)
}

// --- Key Grant ---

type KeyGrantResponse struct {
	WrappedProjectVaultKey string `json:"wrapped_project_vault_key"` // base64
}

// @Summary		Get project key grant
// @Description	Returns the current user's wrapped Project Vault Key for a project.
// @Tags			projects
// @Produce		json
// @Param			projectID	path		string	true	"Project UUID"
// @Success		200			{object}	KeyGrantResponse
// @Failure		404			{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/projects/{projectID}/key-grant [get]
func (h *ProjectsHandler) GetKeyGrant(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}

	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}

	// First, resolve the organization for this project
	orgID, err := h.getProjectOrgID(projectID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to resolve project organization"})
		return
	}

	var grant model.ProjectKeyGrants

	// Look up org-scoped grant (project_id, org_id) first
	stmt := SELECT(
		table.ProjectKeyGrants.WrappedProjectVaultKey,
	).FROM(table.ProjectKeyGrants).WHERE(
		table.ProjectKeyGrants.ProjectID.EQ(UUID(projectID)).
			AND(table.ProjectKeyGrants.OrgID.EQ(UUID(orgID))),
	)

	if err := stmt.Query(h.db, &grant); err == nil {
		writeJSON(w, http.StatusOK, KeyGrantResponse{
			WrappedProjectVaultKey: base64.StdEncoding.EncodeToString(grant.WrappedProjectVaultKey),
		})
		return
	}

	// Fall back to user-scoped grant (project_id, user_id)
	stmt = SELECT(
		table.ProjectKeyGrants.WrappedProjectVaultKey,
	).FROM(table.ProjectKeyGrants).WHERE(
		table.ProjectKeyGrants.ProjectID.EQ(UUID(projectID)).
			AND(table.ProjectKeyGrants.UserID.EQ(UUID(userID))),
	)

	if err := stmt.Query(h.db, &grant); err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "no key grant found for this project"})
			return
		}
		slog.Error("projects.key_grant: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch key grant"})
		return
	}

	writeJSON(w, http.StatusOK, KeyGrantResponse{
		WrappedProjectVaultKey: base64.StdEncoding.EncodeToString(grant.WrappedProjectVaultKey),
	})
}

// --- List Key Grants (for rotation and access management) ---

type KeyGrantMember struct {
	UserID    string `json:"user_id"`
	Email     string `json:"email"`
	PublicKey string `json:"public_key"` // base64
	HasGrant  bool   `json:"has_grant"`
}

type ListKeyGrantsResponse struct {
	Members []KeyGrantMember `json:"members"`
}

// ListKeyGrants returns ALL org members for a project, with a has_grant flag indicating
// whether they have a key grant. Members without vaults (no public_key) are excluded.
// Used for DEK rotation (re-wrap for all) and access management (grant new members).
//
//	@Summary		List key grants
//	@Description	Returns all org members with vault keys and their grant status. Used during DEK rotation and access management.
//	@Tags			rotation
//	@Produce		json
//	@Param			projectID	path		string	true	"Project UUID"
//	@Success		200			{object}	ListKeyGrantsResponse
//	@Failure		400			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/projects/{projectID}/key-grants [get]
func (h *ProjectsHandler) ListKeyGrants(w http.ResponseWriter, r *http.Request) {
	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	om := table.Members.AS("om")
	p := table.Projects.AS("p")
	i := table.Identities.AS("i")
	pkg := table.ProjectKeyGrants.AS("pkg")

	type keyGrantRow struct {
		UserID    string `alias:"om.user_id"`
		PublicKey []byte `alias:"i.public_key"`
		HasGrant  bool   `alias:"has_grant"`
	}

	stmt := SELECT(
		om.UserID,
		i.PublicKey,
		pkg.UserID.IS_NOT_NULL().AS("has_grant"),
	).FROM(
		om.INNER_JOIN(p, p.ID.EQ(UUID(projectID)).AND(om.OrganizationID.EQ(p.OrganizationID))).
			INNER_JOIN(i, i.IdentityID.EQ(om.UserID)).
			LEFT_JOIN(pkg, pkg.ProjectID.EQ(p.ID).AND(pkg.UserID.EQ(om.UserID))),
	).WHERE(
		i.PublicKey.IS_NOT_NULL(),
	)

	var rows []keyGrantRow
	if err := stmt.QueryContext(r.Context(), h.db, &rows); err != nil {
		slog.Error("list_key_grants: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to list key grants"})
		return
	}

	var memberIDs []uuid.UUID
	for _, row := range rows {
		if uid, err := uuid.Parse(row.UserID); err == nil {
			memberIDs = append(memberIDs, uid)
		}
	}
	profByID, err := user_lookup.BatchByIDs(r.Context(), h.db, memberIDs)
	if err != nil {
		slog.Error("list_key_grants: user lookup", "error", err)
	}

	members := make([]KeyGrantMember, 0, len(rows))
	for _, row := range rows {
		email := ""
		if p, ok := profByID[row.UserID]; ok {
			email = p.Email
		}
		members = append(members, KeyGrantMember{
			UserID:    row.UserID,
			Email:     email,
			PublicKey: base64.StdEncoding.EncodeToString(row.PublicKey),
			HasGrant:  row.HasGrant,
		})
	}

	writeJSON(w, http.StatusOK, ListKeyGrantsResponse{Members: members})
}

// --- Grant Access ---

type GrantAccessRequest struct {
	Grants []struct {
		UserID                 string `json:"user_id"`
		WrappedProjectVaultKey string `json:"wrapped_project_vault_key"` // base64
	} `json:"grants"`
}

// GrantAccess batch-upserts project key grants for one or more org members.
// Used to give new members access without requiring a full DEK rotation.
//
//	@Summary		Grant project access
//	@Description	Upserts key grants for the specified users. Each grant contains the Project Vault Key wrapped with that user's public key.
//	@Tags			rotation
//	@Accept			json
//	@Produce		json
//	@Param			projectID	path		string				true	"Project UUID"
//	@Param			body		body		GrantAccessRequest	true	"Grants to upsert"
//	@Success		200			{object}	map[string]string
//	@Failure		400			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/projects/{projectID}/grants [post]
func (h *ProjectsHandler) GrantAccess(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}

	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	var req GrantAccessRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}
	if len(req.Grants) == 0 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "grants must not be empty"})
		return
	}

	orgID, err := h.getProjectOrgID(projectID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to resolve project organization"})
		return
	}

	// Role check: only org owners and admins can grant access to projects.
	callerID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}
	allowed, err := h.canGrantAccess(callerID, orgID)
	if err != nil {
		slog.Error("grant_access: role check", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify permissions"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "only organization owners and admins can grant access"})
		return
	}

	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to begin transaction"})
		return
	}
	defer tx.Rollback()

	for _, grant := range req.Grants {
		grantUserID, err := uuid.Parse(grant.UserID)
		if err != nil {
			continue
		}
		wrappedKey, err := base64.StdEncoding.DecodeString(grant.WrappedProjectVaultKey)
		if err != nil || len(wrappedKey) == 0 {
			continue
		}
		if err := upsertProjectKeyGrant(r.Context(), tx, projectID, orgID, grantUserID, wrappedKey); err != nil {
			slog.Error("grant_access: upsert", "org_id", orgID, "user_id", grantUserID, "error", err)
		}
	}

	if err := tx.Commit(); err != nil {
		slog.Error("grant_access: commit", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to commit"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// @Summary		Get project key grant (SDK)
// @Description	Returns the **token creator's** wrapped project vault key for the given project (`project_key_grants` row matching token `created_by` and path `projectID`). Used by CLIs and automation to unwrap the project vault key without a browser session. Not a generic lookup for arbitrary users.
// @Tags			sdk
// @Produce		json
// @Param			projectID	path	string	true	"Project ID"
// @Success		200	{object}	KeyGrantResponse
// @Failure		400	{object}	ErrorResponse
// @Failure		401	{object}	ErrorResponse
// @Failure		404	{object}	ErrorResponse	"No grant row for this creator and project"
// @Failure		500	{object}	ErrorResponse
// @Security		BearerAuth
// @Router			/sdk/projects/{projectID}/key-grant [get]
func (h *ProjectsHandler) GetKeyGrantForToken(w http.ResponseWriter, r *http.Request) {
	userID, err := tokenCreatorID(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: err.Error()})
		return
	}

	projectID, err := uuid.Parse(chi.URLParam(r, "projectID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	// First, resolve the organization for this project
	var orgID uuid.UUID
	err = h.db.QueryRowContext(context.Background(),
		"SELECT organization_id FROM projects WHERE id = $1 LIMIT 1",
		projectID,
	).Scan(&orgID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to resolve project organization"})
		return
	}

	var grant model.ProjectKeyGrants

	// Look up the grant by org-scoped key (project_id, org_id) first
	stmt := SELECT(
		table.ProjectKeyGrants.WrappedProjectVaultKey,
	).FROM(table.ProjectKeyGrants).WHERE(
		table.ProjectKeyGrants.ProjectID.EQ(UUID(projectID)).
			AND(table.ProjectKeyGrants.OrgID.EQ(UUID(orgID))),
	)

	if err := stmt.Query(h.db, &grant); err == nil {
		writeJSON(w, http.StatusOK, KeyGrantResponse{
			WrappedProjectVaultKey: base64.StdEncoding.EncodeToString(grant.WrappedProjectVaultKey),
		})
		return
	}

	// Fall back to user-scoped grant (project_id, user_id) as fallback
	stmt = SELECT(
		table.ProjectKeyGrants.WrappedProjectVaultKey,
	).FROM(table.ProjectKeyGrants).WHERE(
		table.ProjectKeyGrants.ProjectID.EQ(UUID(projectID)).
			AND(table.ProjectKeyGrants.UserID.EQ(UUID(userID))),
	)

	if err := stmt.Query(h.db, &grant); err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "no key grant found for this project"})
			return
		}
		slog.Error("projects.key_grant_for_token: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch key grant"})
		return
	}

	writeJSON(w, http.StatusOK, KeyGrantResponse{
		WrappedProjectVaultKey: base64.StdEncoding.EncodeToString(grant.WrappedProjectVaultKey),
	})
}

// --- SDK Vault Material ---

type VaultMaterialResponse struct {
	Salt              string             `json:"salt"`                // base64
	VaultKeyType      model.VaultKeyType `json:"vault_key_type"`      // "pin" or "passphrase"
	WrappedDEK        string             `json:"wrapped_dek"`         // base64
	WrappedPrivateKey string             `json:"wrapped_private_key"` // base64
	PublicKey         string             `json:"public_key"`          // base64
}

// @Summary		Get vault material
// @Description	Returns the token creator's vault crypto material for client-side key derivation.
// @Tags			sdk
// @Produce		json
// @Success		200	{object}	VaultMaterialResponse
// @Failure		404	{object}	ErrorResponse
// @Security		BearerAuth
// @Router			/sdk/vault [get]
func (h *ProjectsHandler) GetVaultMaterial(w http.ResponseWriter, r *http.Request) {
	userID, err := tokenCreatorID(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: err.Error()})
		return
	}

	var user model.Identities
	stmt := SELECT(
		table.Identities.Salt,
		table.Identities.VaultKeyType,
		table.Identities.WrappedDek,
		table.Identities.WrappedPrivateKey,
		table.Identities.PublicKey,
	).FROM(table.Identities).WHERE(table.Identities.IdentityID.EQ(UUID(userID)))

	if err := stmt.Query(h.db, &user); err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "vault not set up for this user"})
			return
		}
		slog.Error("vault_material: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch vault material"})
		return
	}

	writeJSON(w, http.StatusOK, VaultMaterialResponse{
		Salt:              base64.StdEncoding.EncodeToString(user.Salt),
		VaultKeyType:      user.VaultKeyType,
		WrappedDEK:        base64.StdEncoding.EncodeToString(user.WrappedDek),
		WrappedPrivateKey: base64.StdEncoding.EncodeToString(user.WrappedPrivateKey),
		PublicKey:         base64.StdEncoding.EncodeToString(user.PublicKey),
	})
}

// VerifyVaultRequest represents a request to verify the vault key.
type VerifyVaultRequest struct {
	AuthKeyHash string `json:"auth_key_hash"`
}

// @Summary		Verify vault key
// @Description	Verifies the user's Vault Key via the auth key hash without exposing it.
// @Tags			sdk
// @Accept		json
// @Produce		json
// @Param		body	body	VerifyVaultRequest	true	"Auth key hash"
// @Success		200		"Vault key is correct"
// @Failure		400		{object}	ErrorResponse
// @Failure		401		{object}	ErrorResponse
// @Failure		403		{object}	ErrorResponse "Wrong vault key"
// @Security		BearerAuth
// @Router			/sdk/vault/verify [post]
func (h *ProjectsHandler) VerifyVaultKey(w http.ResponseWriter, r *http.Request) {
	userID, err := tokenCreatorID(r)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: err.Error()})
		return
	}

	var req VerifyVaultRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	submittedHash, err := decodeBase64Field(req.AuthKeyHash, "auth_key_hash")
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in auth_key_hash"})
		return
	}

	var user model.Identities
	if err := SELECT(table.Identities.AuthKeyHash).
		FROM(table.Identities).
		WHERE(table.Identities.IdentityID.EQ(UUID(userID))).
		Query(h.db, &user); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify vault key"})
		return
	}

	if subtle.ConstantTimeCompare(user.AuthKeyHash, submittedHash) != 1 {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "Wrong Vault Key"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// --- Stats ---

type ProjectStatsResponse struct {
	TotalSecrets       int            `json:"total_secrets"`
	SecretsByEnv       map[string]int `json:"secrets_by_env"`
	TotalServiceTokens int            `json:"total_service_tokens"`
	TotalAuditLogs     int            `json:"total_audit_logs"`
}

// @Summary		Get project stats
// @Description	Get summary statistics for a project (secrets, tokens, audit logs).
// @Tags			projects
// @Produce		json
// @Param			projectID	path		string	true	"Project ID"
// @Success		200			{object}	ProjectStatsResponse
// @Failure		400			{object}	ErrorResponse
// @Failure		500			{object}	ErrorResponse
// @Security		SessionAuth
// @Router			/projects/{projectID}/stats [get]
func (h *ProjectsHandler) GetStats(w http.ResponseWriter, r *http.Request) {
	projectIDStr := chi.URLParam(r, "projectID")
	projectID, err := uuid.Parse(projectIDStr)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project ID"})
		return
	}

	// 1. Secrets count by environment
	secretsStmt := SELECT(
		table.VaultItems.Environment,
		COUNT(table.VaultItems.ID).AS("count"),
	).FROM(table.VaultItems).
		WHERE(table.VaultItems.ProjectID.EQ(UUID(projectID))).
		GROUP_BY(table.VaultItems.Environment)

	var secretCounts []struct {
		Environment string `alias:"vault_items.environment"`
		Count       int    `alias:"count"`
	}
	if err := secretsStmt.Query(h.db, &secretCounts); err != nil {
		slog.Error("get project stats: secrets count", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch project stats"})
		return
	}

	totalSecrets := 0
	secretsByEnv := make(map[string]int)
	for _, sc := range secretCounts {
		secretsByEnv[sc.Environment] = sc.Count
		totalSecrets += sc.Count
	}

	// 2. Tokens count
	var tokensCount struct {
		Count int `alias:"count"`
	}
	tokensStmt := SELECT(COUNT(table.ServiceTokens.ID).AS("count")).
		FROM(table.ServiceTokens).
		WHERE(table.ServiceTokens.ProjectID.EQ(UUID(projectID)))
	if err := tokensStmt.Query(h.db, &tokensCount); err != nil {
		slog.Error("get project stats: tokens count", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch project stats"})
		return
	}

	// 3. Audit logs count
	var auditCount struct {
		Count int `alias:"count"`
	}
	auditStmt := SELECT(COUNT(table.AuditLogs.ID).AS("count")).
		FROM(table.AuditLogs).
		WHERE(table.AuditLogs.ProjectID.EQ(UUID(projectID)))
	if err := auditStmt.Query(h.db, &auditCount); err != nil {
		slog.Error("get project stats: audit logs count", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch project stats"})
		return
	}

	writeJSON(w, http.StatusOK, ProjectStatsResponse{
		TotalSecrets:       totalSecrets,
		SecretsByEnv:       secretsByEnv,
		TotalServiceTokens: tokensCount.Count,
		TotalAuditLogs:     auditCount.Count,
	})
}

func tokenCreatorID(r *http.Request) (uuid.UUID, error) {
	info := middleware.GetTokenInfo(r.Context())
	if info == nil || info.CreatedBy == "" {
		return uuid.Nil, fmt.Errorf("could not resolve token creator")
	}
	return uuid.Parse(info.CreatedBy)
}
