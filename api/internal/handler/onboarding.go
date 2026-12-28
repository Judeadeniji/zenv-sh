package handler

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	. "github.com/go-jet/jet/v2/postgres"
	"github.com/go-jet/jet/v2/qrm"
	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/api/internal/middleware"
	"github.com/Judeadeniji/zenv-sh/api/internal/store/gen/zenv/public/model"
	"github.com/Judeadeniji/zenv-sh/api/internal/store/gen/zenv/public/table"
)

// OnboardingHandler serves the resumable onboarding state machine.
type OnboardingHandler struct {
	db *sql.DB
}

func NewOnboardingHandler(db *sql.DB) *OnboardingHandler {
	return &OnboardingHandler{db: db}
}

// OnboardingStateResponse is returned from GET/PATCH /onboarding.
type OnboardingStateResponse struct {
	Step              string  `json:"step"`
	Completed         bool    `json:"completed"`
	OrgID             *string `json:"org_id,omitempty"`
	PendingProjectID  *string `json:"pending_project_id,omitempty"`
	ProjectID         *string `json:"project_id,omitempty"`
	RunID             string  `json:"run_id"`
	InvitationID      *string `json:"invitation_id,omitempty"`
	ProjectSkipped    bool    `json:"project_skipped"`
	ImportSkipped     bool    `json:"import_skipped"`
	ImportCompletedAt *string `json:"import_completed_at,omitempty"`
}

// OnboardingPatchRequest is accepted by PATCH /onboarding.
type OnboardingPatchRequest struct {
	InvitationID      *string `json:"invitation_id,omitempty"`
	OrgID             *string `json:"org_id,omitempty"`
	PendingProjectID  *string `json:"pending_project_id,omitempty"`
	ProjectID         *string `json:"project_id,omitempty"`
	ProjectSkipped    *bool   `json:"project_skipped,omitempty"`
	ImportSkipped     *bool   `json:"import_skipped,omitempty"`
	ImportCompletedAt *string `json:"import_completed_at,omitempty"`
}

// Get returns the canonical onboarding state for the authenticated user.
//
//	@Tags		onboarding
//	@Produce	json
//	@Success	200	{object}	OnboardingStateResponse	"Returns the current onboarding step and state for the authenticated user"
//	@Router		/onboarding [get]
func (h *OnboardingHandler) Get(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "invalid session"})
		return
	}

	var state model.OnboardingStates
	err = SELECT(table.OnboardingStates.AllColumns).
		FROM(table.OnboardingStates).
		WHERE(table.OnboardingStates.UserID.EQ(UUID(userID))).
		QueryContext(r.Context(), h.db, &state)

	if errors.Is(err, qrm.ErrNoRows) {
		now := time.Now().UTC()
		state = model.OnboardingStates{
			UserID:    userID,
			RunID:     uuid.New(),
			CreatedAt: now,
			UpdatedAt: now,
		}
		if _, err := table.OnboardingStates.INSERT(
			table.OnboardingStates.UserID,
			table.OnboardingStates.RunID,
			table.OnboardingStates.CreatedAt,
			table.OnboardingStates.UpdatedAt,
		).VALUES(
			UUID(userID),
			UUID(state.RunID),
			now,
			now,
		).ON_CONFLICT(table.OnboardingStates.UserID).DO_NOTHING().ExecContext(r.Context(), h.db); err != nil {
			slog.Error("onboarding: create default state", "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to load onboarding"})
			return
		}
		if err := SELECT(table.OnboardingStates.AllColumns).
			FROM(table.OnboardingStates).
			WHERE(table.OnboardingStates.UserID.EQ(UUID(userID))).
			QueryContext(r.Context(), h.db, &state); err != nil {
			slog.Error("onboarding: reload created state", "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to load onboarding"})
			return
		}
	} else if err != nil {
		slog.Error("onboarding: get state", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to load onboarding"})
		return
	}

	writeJSON(w, http.StatusOK, onboardingResponse(state, sess.HasIdentity))
}

// Patch records monotonic onboarding facts and returns the canonical state.
//
//	@Tags		onboarding
//	@Accept		json
//	@Produce	json
//	@Param		body	body		OnboardingPatchRequest	true	"Onboarding state update"
//	@Success	200		{object}	OnboardingStateResponse	"Updates onboarding state and returns the current canonical state"
//	@Router		/onboarding [patch]
func (h *OnboardingHandler) Patch(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "invalid session"})
		return
	}

	var req OnboardingPatchRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}

	tx, err := h.db.Begin()
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	defer tx.Rollback()

	var state model.OnboardingStates
	err = SELECT(table.OnboardingStates.AllColumns).
		FROM(table.OnboardingStates).
		WHERE(table.OnboardingStates.UserID.EQ(UUID(userID))).
		QueryContext(r.Context(), tx, &state)

	if errors.Is(err, qrm.ErrNoRows) {
		now := time.Now().UTC()
		state = model.OnboardingStates{
			UserID:    userID,
			RunID:     uuid.New(),
			CreatedAt: now,
			UpdatedAt: now,
		}
		if _, err := table.OnboardingStates.INSERT(
			table.OnboardingStates.UserID,
			table.OnboardingStates.RunID,
			table.OnboardingStates.CreatedAt,
			table.OnboardingStates.UpdatedAt,
		).VALUES(
			UUID(userID),
			UUID(state.RunID),
			now,
			now,
		).ON_CONFLICT(table.OnboardingStates.UserID).DO_NOTHING().ExecContext(r.Context(), tx); err != nil {
			slog.Error("onboarding: insert default state", "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update onboarding"})
			return
		}
		if err := SELECT(table.OnboardingStates.AllColumns).
			FROM(table.OnboardingStates).
			WHERE(table.OnboardingStates.UserID.EQ(UUID(userID))).
			QueryContext(r.Context(), tx, &state); err != nil {
			slog.Error("onboarding: reload default state", "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update onboarding"})
			return
		}
	} else if err != nil {
		slog.Error("onboarding: load state for patch", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update onboarding"})
		return
	}

	if state.CompletedAt != nil {
		// Terminal states are immutable; repeated patches are idempotent reads.
		writeJSON(w, http.StatusOK, onboardingResponse(state, sess.HasIdentity))
		return
	}

	if req.InvitationID != nil {
		// Empty string explicitly clears a pending invitation (e.g. expired invite).
		if *req.InvitationID == "" {
			state.InvitationID = nil
		} else {
			state.InvitationID = req.InvitationID
		}
	}
	if req.OrgID != nil {
		orgID, err := uuid.Parse(*req.OrgID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid org_id"})
			return
		}
		if state.OrgID == nil {
			member, err := isOrgMember(r.Context(), tx, userID, orgID)
			if err != nil {
				writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify org membership"})
				return
			}
			if !member {
				writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "not a member of organization"})
				return
			}
		} else if *state.OrgID != orgID {
			writeJSON(w, http.StatusConflict, ErrorResponse{Error: "organization already set"})
			return
		}
		state.OrgID = &orgID
	}
	if req.PendingProjectID != nil && state.ProjectID == nil {
		pid, err := uuid.Parse(*req.PendingProjectID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid pending_project_id"})
			return
		}
		if state.PendingProjectID != nil && *state.PendingProjectID != pid {
			writeJSON(w, http.StatusConflict, ErrorResponse{Error: "pending project already set"})
			return
		}
		state.PendingProjectID = &pid
	}
	if req.ProjectID != nil && state.ProjectID == nil {
		pid, err := uuid.Parse(*req.ProjectID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid project_id"})
			return
		}
		var proj struct {
			OrganizationID uuid.UUID `alias:"projects.organization_id"`
		}
		if err := SELECT(table.Projects.OrganizationID).
			FROM(table.Projects).
			WHERE(table.Projects.ID.EQ(UUID(pid))).
			QueryContext(r.Context(), tx, &proj); err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "unknown project"})
			return
		}
		if state.OrgID == nil || *state.OrgID != proj.OrganizationID {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "project does not belong to onboarding organization"})
			return
		}
		state.ProjectID = &pid
		state.PendingProjectID = nil
	}
	if req.ProjectSkipped != nil && *req.ProjectSkipped {
		state.ProjectSkipped = true
	}
	if req.ImportSkipped != nil && *req.ImportSkipped {
		state.ImportSkipped = true
	}
	if req.ImportCompletedAt != nil && *req.ImportCompletedAt != "" && state.ImportCompletedAt == nil {
		t, err := time.Parse(time.RFC3339Nano, *req.ImportCompletedAt)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid import_completed_at"})
			return
		}
		state.ImportCompletedAt = &t
	}

	if onboardingComplete(state) && state.CompletedAt == nil {
		now := time.Now().UTC()
		state.CompletedAt = &now
	}
	state.UpdatedAt = time.Now().UTC()

	if _, err := table.OnboardingStates.UPDATE(
		table.OnboardingStates.InvitationID,
		table.OnboardingStates.OrgID,
		table.OnboardingStates.PendingProjectID,
		table.OnboardingStates.ProjectID,
		table.OnboardingStates.ProjectSkipped,
		table.OnboardingStates.ImportSkipped,
		table.OnboardingStates.ImportCompletedAt,
		table.OnboardingStates.CompletedAt,
		table.OnboardingStates.UpdatedAt,
	).SET(
		state.InvitationID,
		state.OrgID,
		state.PendingProjectID,
		state.ProjectID,
		state.ProjectSkipped,
		state.ImportSkipped,
		state.ImportCompletedAt,
		state.CompletedAt,
		state.UpdatedAt,
	).WHERE(table.OnboardingStates.UserID.EQ(UUID(userID))).
		ExecContext(r.Context(), tx); err != nil {
		slog.Error("onboarding: update state", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update onboarding"})
		return
	}

	if err := tx.Commit(); err != nil {
		slog.Error("onboarding: commit", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to update onboarding"})
		return
	}

	writeJSON(w, http.StatusOK, onboardingResponse(state, sess.HasIdentity))
}

func onboardingResponse(state model.OnboardingStates, vaultReady bool) OnboardingStateResponse {
	resp := OnboardingStateResponse{
		Step:           onboardingStep(vaultReady, state),
		Completed:      state.CompletedAt != nil,
		RunID:          state.RunID.String(),
		ProjectSkipped: state.ProjectSkipped,
		ImportSkipped:  state.ImportSkipped,
	}
	if state.OrgID != nil {
		s := state.OrgID.String()
		resp.OrgID = &s
	}
	if state.PendingProjectID != nil {
		s := state.PendingProjectID.String()
		resp.PendingProjectID = &s
	}
	if state.ProjectID != nil {
		s := state.ProjectID.String()
		resp.ProjectID = &s
	}
	if state.InvitationID != nil {
		resp.InvitationID = state.InvitationID
	}
	if state.ImportCompletedAt != nil {
		s := state.ImportCompletedAt.Format(time.RFC3339)
		resp.ImportCompletedAt = &s
	}
	return resp
}

func onboardingComplete(s model.OnboardingStates) bool {
	if s.CompletedAt != nil {
		return true
	}
	if s.OrgID == nil {
		return false
	}
	if s.ProjectSkipped {
		return true
	}
	if s.ProjectID == nil {
		return false
	}
	return s.ImportSkipped || s.ImportCompletedAt != nil
}

func onboardingStep(vaultReady bool, s model.OnboardingStates) string {
	if !vaultReady {
		return "vault"
	}
	if s.CompletedAt != nil {
		return "done"
	}
	if s.InvitationID != nil && s.OrgID == nil {
		return "invite"
	}
	if s.OrgID == nil {
		return "org"
	}
	if s.ProjectSkipped {
		return "done"
	}
	if s.ProjectID == nil {
		return "project"
	}
	if s.ImportSkipped || s.ImportCompletedAt != nil {
		return "done"
	}
	return "import"
}
