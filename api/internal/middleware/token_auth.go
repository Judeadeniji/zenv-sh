package middleware

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"net/http"
	"strings"
	"time"

	. "github.com/go-jet/jet/v2/postgres"
	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/api/internal/audit"
	"github.com/Judeadeniji/zenv-sh/api/internal/store/gen/zenv/public/model"
	"github.com/Judeadeniji/zenv-sh/api/internal/store/gen/zenv/public/table"
)

type tokenContextKey string

const (
	tokenInfoKey tokenContextKey = "token_info"
)

// TokenInfo represents the authenticated service token's scope.
type TokenInfo struct {
	TokenID     string
	ProjectID   string
	Environment model.Environment
	Permission  model.Permission // read | create | update | delete | write | read_write
	CreatedBy   string           // zEnv user ID of the token creator
	ExpiresAt   *time.Time       // nil means the token does not expire
}

// IsWriteAllowed returns true if this token may perform any write operation.
func (t *TokenInfo) IsWriteAllowed() bool {
	switch t.Permission {
	case model.Permission_Create, model.Permission_Update, model.Permission_Delete,
		model.Permission_Write, model.Permission_ReadWrite:
		return true
	}
	return false
}

// CanRead reports whether the token may read secrets.
func (t *TokenInfo) CanRead() bool {
	return t.Permission == model.Permission_Read || t.Permission == model.Permission_ReadWrite
}

// CanCreate reports whether the token may create secrets.
func (t *TokenInfo) CanCreate() bool {
	return t.Permission == model.Permission_Create ||
		t.Permission == model.Permission_Write || t.Permission == model.Permission_ReadWrite
}

// CanUpdate reports whether the token may update/overwrite secrets, patch
// metadata, or roll back versions.
func (t *TokenInfo) CanUpdate() bool {
	return t.Permission == model.Permission_Update ||
		t.Permission == model.Permission_Write || t.Permission == model.Permission_ReadWrite
}

// CanDelete reports whether the token may delete secrets.
func (t *TokenInfo) CanDelete() bool {
	return t.Permission == model.Permission_Delete ||
		t.Permission == model.Permission_Write || t.Permission == model.Permission_ReadWrite
}

// CanManageTokens reports whether the token may perform token-management or
// developer-unlock operations. Only a read_write ("developer") token may do
// so, and handlers further attenuate it to its own project/environment:
// read-only or granular write tokens minted for CI must never be able to
// mint/revoke tokens or fetch the creator's personal vault material.
func (t *TokenInfo) CanManageTokens() bool {
	return t.Permission == model.Permission_ReadWrite
}

// GetTokenInfo retrieves token info from the request context.
func GetTokenInfo(ctx context.Context) *TokenInfo {
	info, _ := ctx.Value(tokenInfoKey).(*TokenInfo)
	return info
}

// TokenAuth is middleware that authenticates requests via Bearer token.
// It hashes the token, looks it up in the database, checks revocation and expiry,
// and injects TokenInfo into the context.
type TokenAuth struct {
	db *sql.DB
}

func NewTokenAuth(db *sql.DB) *TokenAuth {
	return &TokenAuth{db: db}
}

// Authenticate validates the service token and injects scope into context.
func (ta *TokenAuth) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader := r.Header.Get("Authorization")
		if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
			jsonError(w, "missing or invalid Authorization header", http.StatusUnauthorized)
			return
		}

		tokenPlaintext := strings.TrimPrefix(authHeader, "Bearer ")
		if !strings.HasPrefix(tokenPlaintext, "ze_") {
			jsonError(w, "invalid token format", http.StatusUnauthorized)
			return
		}

		// Hash the token and look it up.
		hash := sha256.Sum256([]byte(tokenPlaintext))

		var token model.ServiceTokens
		stmt := SELECT(
			table.ServiceTokens.ID,
			table.ServiceTokens.ProjectID,
			table.ServiceTokens.Environment,
			table.ServiceTokens.Permission,
			table.ServiceTokens.CreatedBy,
			table.ServiceTokens.RevokedAt,
			table.ServiceTokens.ExpiresAt,
		).FROM(table.ServiceTokens).WHERE(
			table.ServiceTokens.TokenHash.EQ(Bytea(hash[:])),
		)

		if err := stmt.Query(ta.db, &token); err != nil {
			jsonError(w, "invalid token", http.StatusUnauthorized)
			return
		}

		// Check revocation.
		if token.RevokedAt != nil {
			jsonError(w, "token has been revoked", http.StatusUnauthorized)
			return
		}

		// Check expiry.
		if token.ExpiresAt != nil && token.ExpiresAt.Before(time.Now()) {
			jsonError(w, "token has expired", http.StatusUnauthorized)
			return
		}

		info := &TokenInfo{
			TokenID:     token.ID.String(),
			ProjectID:   token.ProjectID.String(),
			Environment: token.Environment,
			Permission:  token.Permission,
			ExpiresAt:   token.ExpiresAt,
		}
		if token.CreatedBy != nil {
			info.CreatedBy = token.CreatedBy.String()
		}

		ctx := context.WithValue(r.Context(), tokenInfoKey, info)
		if tid, err := uuid.Parse(info.TokenID); err == nil {
			ctx = audit.SetTokenID(ctx, tid)
		}
		if info.CreatedBy != "" {
			if uid, err := uuid.Parse(info.CreatedBy); err == nil {
				ctx = audit.SetUserID(ctx, uid)
			}
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireRead rejects requests from tokens without read permission
// (e.g. create/update/delete/write-only tokens must not read secrets).
func RequireRead(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := GetTokenInfo(r.Context())
		if info == nil || !info.CanRead() {
			jsonError(w, "read permission required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireReadWrite rejects requests from tokens that are not read_write
// developer tokens (token management, vault-material/unlock endpoints).
func RequireReadWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := GetTokenInfo(r.Context())
		if info == nil || !info.CanManageTokens() {
			jsonError(w, "read_write permission required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireWrite rejects requests from tokens without any write permission.
func RequireWrite(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := GetTokenInfo(r.Context())
		if info == nil || !info.IsWriteAllowed() {
			jsonError(w, "write permission required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireCreate rejects tokens that cannot create secrets.
func RequireCreate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := GetTokenInfo(r.Context())
		if info == nil || !info.CanCreate() {
			jsonError(w, "create permission required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireUpdate rejects tokens that cannot update secrets, patch metadata,
// or roll back versions.
func RequireUpdate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := GetTokenInfo(r.Context())
		if info == nil || !info.CanUpdate() {
			jsonError(w, "update permission required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireDelete rejects tokens that cannot delete secrets.
func RequireDelete(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		info := GetTokenInfo(r.Context())
		if info == nil || !info.CanDelete() {
			jsonError(w, "delete permission required", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
