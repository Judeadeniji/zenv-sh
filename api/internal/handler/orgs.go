package handler

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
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

// lookupOrgMemberRole returns the member's role in the org, or "" if not a member.
// userID is the Better Auth user id (what members.user_id stores).
func lookupOrgMemberRole(ctx context.Context, db qrm.Queryable, userID, orgID uuid.UUID) (string, error) {
	var row struct {
		Role string `alias:"members.role"`
	}
	err := SELECT(table.Members.Role).
		FROM(table.Members).
		WHERE(
			table.Members.UserID.EQ(UUID(userID)).
				AND(table.Members.OrganizationID.EQ(UUID(orgID))),
		).
		LIMIT(1).
		QueryContext(ctx, db, &row)
	if err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	return row.Role, nil
}

func isOrgMember(ctx context.Context, db qrm.Queryable, userID, orgID uuid.UUID) (bool, error) {
	role, err := lookupOrgMemberRole(ctx, db, userID, orgID)
	if err != nil {
		return false, err
	}
	return role != "", nil
}

func canManageOrg(ctx context.Context, db qrm.Queryable, userID, orgID uuid.UUID) (bool, error) {
	role, err := lookupOrgMemberRole(ctx, db, userID, orgID)
	if err != nil {
		return false, err
	}
	return role == "owner" || role == "admin", nil
}

// getUserOrgKeyGrant returns the member's wrapped organization private key
// row, or nil when no grant exists.
func getUserOrgKeyGrant(ctx context.Context, db qrm.Queryable, orgID, userID uuid.UUID) (*model.OrgKeyGrants, error) {
	var grant model.OrgKeyGrants
	err := SELECT(
		table.OrgKeyGrants.OrgID,
		table.OrgKeyGrants.UserID,
		table.OrgKeyGrants.WrappedOrgPrivateKey,
	).FROM(table.OrgKeyGrants).WHERE(
		table.OrgKeyGrants.OrgID.EQ(UUID(orgID)).
			AND(table.OrgKeyGrants.UserID.EQ(UUID(userID))),
	).QueryContext(ctx, db, &grant)
	if err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	if len(grant.WrappedOrgPrivateKey) == 0 {
		return nil, nil
	}
	return &grant, nil
}

// orgKeypairExists reports whether an organization has an uploaded public key.
func orgKeypairExists(ctx context.Context, db qrm.Queryable, orgID uuid.UUID) (bool, error) {
	var row struct {
		PublicKey []byte `alias:"org_keypairs.public_key"`
	}
	err := SELECT(table.OrgKeypairs.PublicKey).
		FROM(table.OrgKeypairs).
		WHERE(table.OrgKeypairs.OrgID.EQ(UUID(orgID))).
		QueryContext(ctx, db, &row)
	if err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return len(row.PublicKey) > 0, nil
}

// OrgsHandler handles zero-knowledge organization key material.
//
// The server only stores the organization's public key (`org_keypairs`) and
// per-member wrapped copies of the private key (`org_key_grants`). It never
// generates, derives, or unwraps private key material.
type OrgsHandler struct {
	db *sql.DB
}

func NewOrgsHandler(db *sql.DB) *OrgsHandler {
	return &OrgsHandler{db: db}
}

// --- Organization keypair ---

type OrgKeypairResponse struct {
	PublicKey string `json:"public_key"` // base64
	HasGrant  bool   `json:"has_grant"`  // caller has a wrapped org private key
}

// GetOrgKeypair returns the organization's public key and whether the caller
// has a wrapped copy of the private key.
//
//	@Summary		Get organization public key
//	@Description	Returns the client-generated X25519 organization public key. The server never stores the unwrapped private key.
//	@Tags			orgs
//	@Produce		json
//	@Param			orgID	path		string	true	"Organization UUID"
//	@Success		200		{object}	OrgKeypairResponse
//	@Failure		401		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/orgs/{orgID}/keypair [get]
func (h *OrgsHandler) GetOrgKeypair(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization ID"})
		return
	}
	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}

	member, err := isOrgMember(r.Context(), h.db, userID, orgID)
	if err != nil {
		slog.Error("org.keypair.get: membership", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify memberships"})
		return
	}
	if !member {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "not a member of this organization"})
		return
	}

	var keypair model.OrgKeypairs
	err = SELECT(table.OrgKeypairs.PublicKey).
		FROM(table.OrgKeypairs).
		WHERE(table.OrgKeypairs.OrgID.EQ(UUID(orgID))).
		QueryContext(r.Context(), h.db, &keypair)
	if err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "organization keypair not found"})
			return
		}
		slog.Error("org.keypair.get: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch organization keypair"})
		return
	}

	hasGrant, err := orgKeyGrantExists(r.Context(), h.db, orgID, userID)
	if err != nil {
		slog.Error("org.keypair.get: grant lookup", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch organization key grant"})
		return
	}

	writeJSON(w, http.StatusOK, OrgKeypairResponse{
		PublicKey: base64.StdEncoding.EncodeToString(keypair.PublicKey),
		HasGrant:  hasGrant,
	})
}

type CreateOrgKeypairRequest struct {
	PublicKey            string `json:"public_key"`              // base64 X25519 public key
	WrappedOrgPrivateKey string `json:"wrapped_org_private_key"` // base64 — private key wrapped with creator's public key
}

// CreateOrgKeypair stores a client-generated organization public key and the
// creator's wrapped copy of the matching private key.
//
//	@Summary		Create organization keypair
//	@Description	Stores the client-generated organization public key and the organization private key wrapped with the creator's personal public key.
//	@Tags			orgs
//	@Accept			json
//	@Produce		json
//	@Param			orgID	path		string					true	"Organization UUID"
//	@Param			body	body		CreateOrgKeypairRequest	true	"Org public key + creator's wrapped org private key"
//	@Success		201		{object}	OrgKeypairResponse
//	@Failure		400		{object}	ErrorResponse
//	@Failure		401		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Failure		409		{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/orgs/{orgID}/keypair [post]
func (h *OrgsHandler) CreateOrgKeypair(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization ID"})
		return
	}
	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}

	allowed, err := canManageOrg(r.Context(), h.db, userID, orgID)
	if err != nil {
		slog.Error("org.keypair.create: role check", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify permissions"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "only organization owners and admins can create an organization keypair"})
		return
	}

	var req CreateOrgKeypairRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}
	if req.PublicKey == "" || req.WrappedOrgPrivateKey == "" {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "public_key and wrapped_org_private_key are required"})
		return
	}

	publicKey, err := base64.StdEncoding.DecodeString(req.PublicKey)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in public_key"})
		return
	}
	if len(publicKey) != 32 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "public_key must be a 32-byte X25519 key"})
		return
	}
	wrappedPrivateKey, err := base64.StdEncoding.DecodeString(req.WrappedOrgPrivateKey)
	if err != nil || len(wrappedPrivateKey) == 0 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid wrapped_org_private_key"})
		return
	}

	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	defer tx.Rollback()

	exists, err := orgKeypairExists(r.Context(), tx, orgID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to check organization keypair"})
		return
	}
	if exists {
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: "organization keypair already exists"})
		return
	}

	now := time.Now().UTC()
	_, err = table.OrgKeypairs.INSERT(
		table.OrgKeypairs.ID,
		table.OrgKeypairs.OrgID,
		table.OrgKeypairs.PublicKey,
		table.OrgKeypairs.CreatedAt,
		table.OrgKeypairs.UpdatedAt,
	).VALUES(uuid.New(), orgID, publicKey, now, now).ExecContext(r.Context(), tx)
	if err != nil {
		slog.Error("org.keypair.create: insert keypair", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to create organization keypair"})
		return
	}

	_, err = table.OrgKeyGrants.INSERT(
		table.OrgKeyGrants.ID,
		table.OrgKeyGrants.OrgID,
		table.OrgKeyGrants.UserID,
		table.OrgKeyGrants.WrappedOrgPrivateKey,
		table.OrgKeyGrants.GrantedAt,
	).VALUES(uuid.New(), orgID, userID, wrappedPrivateKey, now).ExecContext(r.Context(), tx)
	if err != nil {
		slog.Error("org.keypair.create: insert grant", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to create organization key grant"})
		return
	}

	if err := tx.Commit(); err != nil {
		slog.Error("org.keypair.create: commit", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to commit organization keypair"})
		return
	}

	writeJSON(w, http.StatusCreated, OrgKeypairResponse{
		PublicKey: base64.StdEncoding.EncodeToString(publicKey),
		HasGrant:  true,
	})
}

// --- Organization key grants ---

func orgKeyGrantExists(ctx context.Context, db qrm.Queryable, orgID, userID uuid.UUID) (bool, error) {
	grant, err := getUserOrgKeyGrant(ctx, db, orgID, userID)
	if err != nil {
		return false, err
	}
	return grant != nil, nil
}

type OrgKeyGrantResponse struct {
	WrappedOrgPrivateKey string `json:"wrapped_org_private_key"` // base64
}

// GetOrgKeyGrant returns the caller's wrapped organization private key.
//
//	@Summary		Get organization key grant
//	@Description	Returns the organization private key wrapped with the caller's personal public key. The server cannot unwrap it.
//	@Tags			orgs
//	@Produce		json
//	@Param			orgID	path		string	true	"Organization UUID"
//	@Success		200		{object}	OrgKeyGrantResponse
//	@Failure		401		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Failure		404		{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/orgs/{orgID}/key-grant [get]
func (h *OrgsHandler) GetOrgKeyGrant(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization ID"})
		return
	}
	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}

	member, err := isOrgMember(r.Context(), h.db, userID, orgID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify membership"})
		return
	}
	if !member {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "not a member of this organization"})
		return
	}

	var grant model.OrgKeyGrants
	err = SELECT(table.OrgKeyGrants.WrappedOrgPrivateKey).
		FROM(table.OrgKeyGrants).
		WHERE(
			table.OrgKeyGrants.OrgID.EQ(UUID(orgID)).
				AND(table.OrgKeyGrants.UserID.EQ(UUID(userID))),
		).
		QueryContext(r.Context(), h.db, &grant)
	if err != nil {
		if errors.Is(err, qrm.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "no organization key grant found"})
			return
		}
		slog.Error("org.key_grant.get: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to fetch organization key grant"})
		return
	}

	writeJSON(w, http.StatusOK, OrgKeyGrantResponse{
		WrappedOrgPrivateKey: base64.StdEncoding.EncodeToString(grant.WrappedOrgPrivateKey),
	})
}

type OrgKeyGrantMember struct {
	UserID    string `json:"user_id"`
	Email     string `json:"email"`
	PublicKey string `json:"public_key"` // base64
	HasGrant  bool   `json:"has_grant"`
}

type ListOrgKeyGrantsResponse struct {
	Members []OrgKeyGrantMember `json:"members"`
}

// ListOrgKeyGrants returns org members with vault public keys and whether each
// has a wrapped org private key grant.
//
//	@Summary		List organization key grants
//	@Description	Returns org members who have vaults, their public keys, and whether they hold a wrapped org private key.
//	@Tags			orgs
//	@Produce		json
//	@Param			orgID	path		string	true	"Organization UUID"
//	@Success		200		{object}	ListOrgKeyGrantsResponse
//	@Failure		401		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/orgs/{orgID}/key-grants [get]
func (h *OrgsHandler) ListOrgKeyGrants(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization ID"})
		return
	}
	userID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}

	member, err := isOrgMember(r.Context(), h.db, userID, orgID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify membership"})
		return
	}
	if !member {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "not a member of this organization"})
		return
	}

	const query = `
		SELECT m.user_id::text, i.public_key,
			EXISTS(
				SELECT 1 FROM org_key_grants okg
				WHERE okg.org_id = $1 AND okg.user_id = m.user_id
			) AS has_grant
		FROM members m
		JOIN identities i ON i.identity_id = m.user_id
		WHERE m.organization_id = $1 AND i.public_key IS NOT NULL
	`
	rows, err := h.db.QueryContext(r.Context(), query, orgID)
	if err != nil {
		slog.Error("org.key_grants.list: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to list organization key grants"})
		return
	}
	defer rows.Close()

	type row struct {
		userID    string
		publicKey []byte
		hasGrant  bool
	}
	var found []row
	var ids []uuid.UUID
	for rows.Next() {
		var rr row
		if err := rows.Scan(&rr.userID, &rr.publicKey, &rr.hasGrant); err != nil {
			slog.Error("org.key_grants.list: scan", "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to read organization key grants"})
			return
		}
		found = append(found, rr)
		if id, err := uuid.Parse(rr.userID); err == nil {
			ids = append(ids, id)
		}
	}
	if err := rows.Err(); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to list organization key grants"})
		return
	}

	profiles, err := user_lookup.BatchByIDs(r.Context(), h.db, ids)
	if err != nil {
		slog.Error("org.key_grants.list: user lookup", "error", err)
	}

	members := make([]OrgKeyGrantMember, 0, len(found))
	for _, rr := range found {
		email := ""
		if p, ok := profiles[rr.userID]; ok {
			email = p.Email
		}
		members = append(members, OrgKeyGrantMember{
			UserID:    rr.userID,
			Email:     email,
			PublicKey: base64.StdEncoding.EncodeToString(rr.publicKey),
			HasGrant:  rr.hasGrant,
		})
	}

	writeJSON(w, http.StatusOK, ListOrgKeyGrantsResponse{Members: members})
}

type UpsertOrgKeyGrantsRequest struct {
	Grants []struct {
		UserID               string `json:"user_id"`
		WrappedOrgPrivateKey string `json:"wrapped_org_private_key"` // base64
	} `json:"grants"`
}

// UpsertOrgKeyGrants stores per-member wrapped copies of the organization
// private key. Only org owners/admins can distribute the key.
//
//	@Summary		Grant organization key access
//	@Description	Stores organization private keys wrapped with each target member's personal public key.
//	@Tags			orgs
//	@Accept			json
//	@Produce		json
//	@Param			orgID	path		string						true	"Organization UUID"
//	@Param			body	body		UpsertOrgKeyGrantsRequest	true	"Wrapped org private keys per member"
//	@Success		200		{object}	map[string]string
//	@Failure		400		{object}	ErrorResponse
//	@Failure		401		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/orgs/{orgID}/key-grants [post]
func (h *OrgsHandler) UpsertOrgKeyGrants(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	orgID, err := uuid.Parse(chi.URLParam(r, "orgID"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid organization ID"})
		return
	}
	callerID, err := uuid.Parse(sess.UserID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "invalid session"})
		return
	}

	allowed, err := canManageOrg(r.Context(), h.db, callerID, orgID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify permissions"})
		return
	}
	if !allowed {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "only organization owners and admins can grant organization key access"})
		return
	}

	var req UpsertOrgKeyGrantsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}
	if len(req.Grants) == 0 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "grants must not be empty"})
		return
	}

	hasKeypair, err := orgKeypairExists(r.Context(), h.db, orgID)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to check organization keypair"})
		return
	}
	if !hasKeypair {
		writeJSON(w, http.StatusConflict, ErrorResponse{Error: "organization keypair not initialized"})
		return
	}

	tx, err := h.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "internal error"})
		return
	}
	defer tx.Rollback()

	now := time.Now().UTC()
	for _, grant := range req.Grants {
		targetID, err := uuid.Parse(grant.UserID)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid user_id"})
			return
		}
		wrappedKey, err := base64.StdEncoding.DecodeString(grant.WrappedOrgPrivateKey)
		if err != nil || len(wrappedKey) == 0 {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid base64 in wrapped_org_private_key"})
			return
		}
		member, err := isOrgMember(r.Context(), tx, targetID, orgID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to verify target membership"})
			return
		}
		if !member {
			writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "user is not a member of the organization"})
			return
		}

		_, err = table.OrgKeyGrants.INSERT(
			table.OrgKeyGrants.ID,
			table.OrgKeyGrants.OrgID,
			table.OrgKeyGrants.UserID,
			table.OrgKeyGrants.WrappedOrgPrivateKey,
			table.OrgKeyGrants.GrantedAt,
		).VALUES(uuid.New(), orgID, targetID, wrappedKey, now).
			ON_CONFLICT(table.OrgKeyGrants.OrgID, table.OrgKeyGrants.UserID).
			DO_UPDATE(SET(
				table.OrgKeyGrants.WrappedOrgPrivateKey.SET(table.OrgKeyGrants.EXCLUDED.WrappedOrgPrivateKey),
				table.OrgKeyGrants.GrantedAt.SET(TimestampzT(now)),
			)).
			ExecContext(r.Context(), tx)
		if err != nil {
			slog.Error("org.key_grants.upsert: insert", "user_id", targetID, "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to grant organization key access"})
			return
		}
	}

	if err := tx.Commit(); err != nil {
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to commit organization key grants"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}
