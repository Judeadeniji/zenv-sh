package handler

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/Judeadeniji/zenv-sh/api/internal/middleware"
)

// UsageHandler exposes per-project usage counters for analytics and billing.
//
// Counters live in Redis (hot path) and are drained into the `usage_daily`
// table for historical queries. The server only stores aggregate counts —
// never payload data. This maintains the zero-knowledge invariant.
type UsageHandler struct {
	db  *sql.DB
	rdb *redis.Client
}

func NewUsageHandler(db *sql.DB, rdb *redis.Client) *UsageHandler {
	return &UsageHandler{db: db, rdb: rdb}
}

// UsageEntry is one day's usage for a project/environment.
type UsageEntry struct {
	Date         string `json:"date"`          // YYYY-MM-DD
	Environment  string `json:"environment"`  // development | staging | production
	Requests     int64  `json:"requests"`     // API requests (server-metered)
	EncryptedOps int64  `json:"encrypted_ops"` // client-side encrypt/decrypt ops (SDK heartbeat)
}

// UsageViewResponse aggregates persisted and live counters.
type UsageViewResponse struct {
	ProjectID string        `json:"project_id"`
	Entries   []UsageEntry `json:"entries"`
}

// View returns historical usage for a project, merged with today's live Redis counters.
//
//	@Summary		View project usage
//	@Description	Returns daily API request and encrypted-op counts for a project. Requires session auth.
//	@Tags			usage
//	@Produce		json
//	@Param			projectID	path		string	true	"Project UUID"
//	@Param			start_date	query		string	false	"Start date (YYYY-MM-DD)"
//	@Param			end_date	query		string	false	"End date (YYYY-MM-DD)"
//	@Success		200			{object}	UsageViewResponse
//	@Failure		401			{object}	ErrorResponse
//	@Failure		500			{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/projects/{projectID}/usage [get]
func (h *UsageHandler) View(w http.ResponseWriter, r *http.Request) {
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

	orgID, err := projectOrgID(r.Context(), h.db, projectID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, ErrorResponse{Error: "project not found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to resolve project"})
		return
	}
	if !requireOrgMember(w, r, h.db, orgID) {
		return
	}

	startDate := strings.TrimSpace(r.URL.Query().Get("start_date"))
	endDate := strings.TrimSpace(r.URL.Query().Get("end_date"))
	if startDate == "" {
		startDate = time.Now().UTC().AddDate(0, 0, -30).Format("2006-01-02")
	}
	if endDate == "" {
		endDate = time.Now().UTC().Format("2006-01-02")
	}

	rows, err := h.db.QueryContext(r.Context(), `
		SELECT date::text, env, requests, encrypted_ops
		FROM usage_daily
		WHERE project_id = $1 AND date BETWEEN $2 AND $3
		ORDER BY date ASC
	`, projectID, startDate, endDate)
	if err != nil {
		slog.Error("usage-view: query", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to query usage"})
		return
	}
	defer rows.Close()

	entries := make([]UsageEntry, 0)
	for rows.Next() {
		var e UsageEntry
		if err := rows.Scan(&e.Date, &e.Environment, &e.Requests, &e.EncryptedOps); err != nil {
			slog.Error("usage-view: scan", "error", err)
			writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to query usage"})
			return
		}
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		slog.Error("usage-view: rows", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "failed to query usage"})
		return
	}

	// Merge live Redis counters for today.
	day := time.Now().UTC().Format("2006-01-02")
	reqCount, _ := h.rdb.Get(r.Context(), middleware.UsageReqKeyPrefix+projectID.String()+":"+day).Int64()
	opsCount, _ := h.rdb.Get(r.Context(), middleware.UsageOpsKeyPrefix+projectID.String()+":"+day).Int64()
	if reqCount > 0 || opsCount > 0 {
		entries = append(entries, UsageEntry{
			Date:         day,
			Environment:  "development",
			Requests:     reqCount,
			EncryptedOps: opsCount,
		})
	}

	writeJSON(w, http.StatusOK, UsageViewResponse{
		ProjectID: projectID.String(),
		Entries:   entries,
	})
}

// RecordOpsRequest is the body for RecordOps.
type RecordOpsRequest struct {
	Ops int64 `json:"ops"`
}

// RecordOps accepts an SDK/CLI heartbeat reporting client-side crypto operations.
// Token-authenticated (service token). The project ID is taken from the token
// context, not the request body, so a token can only meter its own project.
//
//	@Summary		Record client-side crypto ops
//	@Description	Increments a per-project encrypted-op counter. Called by SDK/CLI after local encrypt/decrypt operations.
//	@Tags			usage
//	@Accept			json
//	@Produce		json
//	@Param			body	body	RecordOpsRequest	true	"Number of operations"
//	@Success		200		{object}	map[string]string
//	@Failure		401		{object}	ErrorResponse
//	@Router			/sdk/usage/ops [post]
func (h *UsageHandler) RecordOps(w http.ResponseWriter, r *http.Request) {
	info := middleware.GetTokenInfo(r.Context())
	if info == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "service token required"})
		return
	}

	var req RecordOpsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "invalid request body"})
		return
	}
	if req.Ops <= 0 || req.Ops > 10000 {
		writeJSON(w, http.StatusBadRequest, ErrorResponse{Error: "ops must be between 1 and 10000"})
		return
	}

	day := time.Now().UTC().Format("2006-01-02")
	key := middleware.UsageOpsKeyPrefix + info.ProjectID + ":" + day
	h.rdb.IncrBy(r.Context(), key, req.Ops)
	h.rdb.Expire(r.Context(), key, middleware.UsageKeyTTL)

	writeJSON(w, http.StatusOK, map[string]string{"recorded": "ok"})
}

// Drain flushes all Redis usage counters into usage_daily and clears them.
// Admin-only — gated by ADMIN_EMAILS env var.
//
//	@Summary		Drain usage counters
//	@Description	Flushes all Redis usage counters to Postgres. Admin-only.
//	@Tags			usage
//	@Produce		json
//	@Success		200	{object}	map[string]int
//	@Failure		401		{object}	ErrorResponse
//	@Failure		403		{object}	ErrorResponse
//	@Failure		500		{object}	ErrorResponse
//	@Security		SessionAuth
//	@Router			/usage/drain [post]
func (h *UsageHandler) Drain(w http.ResponseWriter, r *http.Request) {
	sess := middleware.GetSession(r.Context())
	if sess == nil {
		writeJSON(w, http.StatusUnauthorized, ErrorResponse{Error: "authentication required"})
		return
	}
	if !isAdmin(sess.Email) {
		writeJSON(w, http.StatusForbidden, ErrorResponse{Error: "admin access required"})
		return
	}

	flushed, err := h.drainCounters(r)
	if err != nil {
		slog.Error("usage-drain", "error", err)
		writeJSON(w, http.StatusInternalServerError, ErrorResponse{Error: "drain failed"})
		return
	}

	writeJSON(w, http.StatusOK, map[string]int{"flushed": flushed})
}

// drainCounters scans Redis for usage keys and upserts them into usage_daily.
func (h *UsageHandler) drainCounters(r *http.Request) (int, error) {
	ctx := r.Context()
	flushed := 0

	for _, prefix := range []string{middleware.UsageReqKeyPrefix, middleware.UsageOpsKeyPrefix} {
		iter := h.rdb.Scan(ctx, 0, prefix+"*", 0).Iterator()
		for iter.Next(ctx) {
			key := iter.Val()
			count, err := h.rdb.Get(ctx, key).Int64()
			if err != nil || count == 0 {
				continue
			}
			// Key format: usage:{req|ops}:{project_id}:{YYYY-MM-DD}
			parts := strings.Split(key, ":")
			if len(parts) != 4 {
				continue
			}
			projectID, err := uuid.Parse(parts[2])
			if err != nil {
				continue
			}
			day := parts[3]

			if err := h.upsertUsage(ctx, projectID, "development", day, prefix, count); err != nil {
				slog.Error("usage-drain: upsert", "error", err, "key", key)
				continue
			}
			h.rdb.Del(ctx, key)
			flushed++
		}
		if err := iter.Err(); err != nil {
			return flushed, err
		}
	}

	return flushed, nil
}

// upsertUsage increments usage_daily for a project/day. Uses raw SQL upsert since
// Go-Jet types are not regenerated for this table yet.
func (h *UsageHandler) upsertUsage(ctx context.Context, projectID uuid.UUID, env, day string, prefix string, count int64) error {
	requests := int64(0)
	encryptedOps := int64(0)
	if prefix == middleware.UsageReqKeyPrefix {
		requests = count
	} else {
		encryptedOps = count
	}

	_, err := h.db.ExecContext(ctx, `
		INSERT INTO usage_daily (id, project_id, env, date, requests, encrypted_ops, created_at, updated_at)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5, now(), now())
		ON CONFLICT (project_id, env, date)
		DO UPDATE SET requests = usage_daily.requests + $4, encrypted_ops = usage_daily.encrypted_ops + $5, updated_at = now()
	`, projectID, env, day, requests, encryptedOps)
	return err
}
