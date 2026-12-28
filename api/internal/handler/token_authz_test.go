package handler_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/amnesia"
	"github.com/Judeadeniji/zenv-sh/api/internal/test_util"
)

// Confirmation tests for the token-authorization holes found in the
// 2026-12-28 production audit (P0-1/P0-2): token create/revoke/destroy had
// no authorization, token scope was unenforced on reads/key-grant/vault
// material, and CanRead() was never called. Each test reproduces a hole
// (now expecting 403) and checks the legitimate flow still works.

// insertServiceToken inserts a token row directly and returns its ID and
// plaintext, so tests can address it by ID and set an expiry.
func insertServiceToken(t *testing.T, projectID uuid.UUID, env, permission string, creator uuid.UUID, expiresAt *time.Time) (uuid.UUID, string) {
	t.Helper()
	plaintext := fmt.Sprintf("ze_%s_%s", env, hex.EncodeToString(amnesia.GenerateKey()))
	hash := sha256.Sum256([]byte(plaintext))
	id := uuid.New()
	var creatorArg interface{}
	if creator != uuid.Nil {
		creatorArg = creator
	}
	var expiresArg interface{}
	if expiresAt != nil {
		expiresArg = *expiresAt
	}
	_, err := ts.DB.Exec(
		`INSERT INTO service_tokens (id, project_id, name, token_hash, environment, permission, created_by, expires_at)
		 VALUES ($1, $2, $3, $4, $5::environment, $6::permission, $7, $8)`,
		id, projectID, "authz-test-"+uuid.New().String()[:8], hash[:], env, permission, creatorArg, expiresArg,
	)
	if err != nil {
		t.Fatalf("insert service token: %v", err)
	}
	return id, plaintext
}

func removeOrgMember(t *testing.T, orgID, userID uuid.UUID) {
	t.Helper()
	if _, err := ts.DB.Exec(
		`DELETE FROM members WHERE organization_id = $1 AND user_id = $2`,
		orgID, userID,
	); err != nil {
		t.Fatalf("remove org member: %v", err)
	}
}

// Session users must not create tokens for projects in orgs they don't
// belong to; org members still can.
func TestTokenAuthz_SessionCreateCrossOrgForbidden(t *testing.T) {
	_, victimID := unlockedSession(t, ts)
	_, victimProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(victimID))

	attackerSess, _ := unlockedSession(t, ts)

	resp := doReqWithCookie(t, "POST", ts.URL+"/v1/tokens", jsonBody{
		"project_id":  victimProjectID.String(),
		"name":        "attacker-token",
		"environment": "production",
		"permission":  "read_write",
	}, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()
}

// Session users must not revoke or destroy another org's tokens; the
// owning org's member still can.
func TestTokenAuthz_SessionRevokeDestroyCrossOrgForbidden(t *testing.T) {
	victimSess, victimID := unlockedSession(t, ts)
	_, victimProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(victimID))
	revokeID, _ := insertServiceToken(t, victimProjectID, "development", "read", uuid.MustParse(victimID), nil)
	destroyID, _ := insertServiceToken(t, victimProjectID, "development", "read", uuid.MustParse(victimID), nil)

	attackerSess, _ := unlockedSession(t, ts)

	resp := doReqWithCookie(t, "DELETE", ts.URL+"/v1/tokens/"+revokeID.String(), nil, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	resp = doReqWithCookie(t, "DELETE", ts.URL+"/v1/tokens/"+destroyID.String()+"/destroy", nil, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Legitimate owner flows still work.
	resp = doReqWithCookie(t, "DELETE", ts.URL+"/v1/tokens/"+revokeID.String(), nil, victimSess)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()

	resp = doReqWithCookie(t, "DELETE", ts.URL+"/v1/tokens/"+destroyID.String()+"/destroy", nil, victimSess)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()
}

// Read-only and granular write tokens must never mint tokens.
func TestTokenAuthz_NonReadWriteTokenCannotMint(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	_, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))

	for _, perm := range []string{"read", "create", "update", "delete", "write"} {
		_, parent := insertServiceToken(t, projectID, "development", perm, uuid.MustParse(ownerID), nil)
		resp := doReq(t, "POST", ts.URL+"/v1/sdk/tokens", jsonBody{
			"project_id":  projectID.String(),
			"name":        "child",
			"environment": "development",
			"permission":  "read",
		}, parent)
		assertStatus(t, resp, http.StatusForbidden)
		resp.Body.Close()
	}
}

// A read_write developer token may mint only inside its own
// project/environment, and the child must not outlive the parent.
func TestTokenAuthz_MintAttenuation(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	_, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	_, otherProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))

	parentExpiry := time.Now().UTC().Add(time.Hour)
	_, parent := insertServiceToken(t, projectID, "development", "read_write", uuid.MustParse(ownerID), &parentExpiry)

	// Cross-project mint: forbidden.
	resp := doReq(t, "POST", ts.URL+"/v1/sdk/tokens", jsonBody{
		"project_id":  otherProjectID.String(),
		"name":        "child",
		"environment": "development",
		"permission":  "read_write",
	}, parent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Cross-environment mint (dev token -> production): forbidden.
	resp = doReq(t, "POST", ts.URL+"/v1/sdk/tokens", jsonBody{
		"project_id":  projectID.String(),
		"name":        "child",
		"environment": "production",
		"permission":  "read_write",
	}, parent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Non-expiring child of an expiring parent: forbidden.
	resp = doReq(t, "POST", ts.URL+"/v1/sdk/tokens", jsonBody{
		"project_id":  projectID.String(),
		"name":        "child",
		"environment": "development",
		"permission":  "read",
	}, parent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Child expiring after the parent: forbidden.
	resp = doReq(t, "POST", ts.URL+"/v1/sdk/tokens", jsonBody{
		"project_id":  projectID.String(),
		"name":        "child",
		"environment": "development",
		"permission":  "read",
		"expires_at":  time.Now().UTC().Add(2 * time.Hour).Format(time.RFC3339),
	}, parent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Legitimate attenuated child (CLI `zenv tokens create` flow): allowed.
	resp = doReq(t, "POST", ts.URL+"/v1/sdk/tokens", jsonBody{
		"project_id":  projectID.String(),
		"name":        "ci-deploy",
		"environment": "development",
		"permission":  "read",
		"expires_at":  time.Now().UTC().Add(30 * time.Minute).Format(time.RFC3339),
	}, parent)
	assertStatus(t, resp, http.StatusCreated)
	resp.Body.Close()
}

// SDK revoke: only read_write tokens, only within their project/environment.
func TestTokenAuthz_SDKRevokeScope(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	_, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	_, otherProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	targetID, _ := insertServiceToken(t, projectID, "development", "read", owner, nil)
	prodTargetID, _ := insertServiceToken(t, projectID, "production", "read", owner, nil)
	otherTargetID, _ := insertServiceToken(t, otherProjectID, "development", "read", owner, nil)

	// Read token cannot revoke anything.
	_, readParent := insertServiceToken(t, projectID, "development", "read", owner, nil)
	resp := doReq(t, "DELETE", ts.URL+"/v1/sdk/tokens/"+targetID.String(), nil, readParent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	_, parent := insertServiceToken(t, projectID, "development", "read_write", owner, nil)

	// Cross-environment and cross-project revokes: forbidden.
	resp = doReq(t, "DELETE", ts.URL+"/v1/sdk/tokens/"+prodTargetID.String(), nil, parent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	resp = doReq(t, "DELETE", ts.URL+"/v1/sdk/tokens/"+otherTargetID.String(), nil, parent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Same-scope revoke (CLI `zenv tokens revoke` flow): allowed.
	resp = doReq(t, "DELETE", ts.URL+"/v1/sdk/tokens/"+targetID.String(), nil, parent)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()
}

// SDK token list: read_write only, own project/environment only.
func TestTokenAuthz_SDKListScope(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	_, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	devID, _ := insertServiceToken(t, projectID, "development", "read", owner, nil)
	prodID, _ := insertServiceToken(t, projectID, "production", "read", owner, nil)

	_, readParent := insertServiceToken(t, projectID, "development", "read", owner, nil)
	resp := doReq(t, "GET", ts.URL+"/v1/sdk/tokens?project_id="+projectID.String(), nil, readParent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	_, parent := insertServiceToken(t, projectID, "development", "read_write", owner, nil)

	resp = doReq(t, "GET", ts.URL+"/v1/sdk/tokens?project_id="+projectID.String()+"&environment=production", nil, parent)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	resp = doReq(t, "GET", ts.URL+"/v1/sdk/tokens?project_id="+projectID.String(), nil, parent)
	assertStatus(t, resp, http.StatusOK)
	var result struct {
		Tokens []struct {
			ID          string `json:"id"`
			Environment string `json:"environment"`
		} `json:"tokens"`
	}
	decodeJSON(t, resp, &result)
	seenDev := false
	for _, tok := range result.Tokens {
		if tok.ID == prodID.String() || tok.Environment != "development" {
			t.Errorf("token list leaked out-of-scope token %+v", tok)
		}
		if tok.ID == devID.String() {
			seenDev = true
		}
	}
	if !seenDev {
		t.Error("expected development token in list")
	}
}

// Granular write-only tokens must not read secrets; read tokens still can.
func TestTokenAuthz_WriteOnlyTokenCannotReadSecrets(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	_, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	_, rwToken := insertServiceToken(t, projectID, "development", "read_write", owner, nil)
	nameHash := base64.StdEncoding.EncodeToString(amnesia.GenerateKey())
	resp := doReq(t, "POST", ts.URL+"/v1/sdk/secrets", jsonBody{
		"project_id":  projectID.String(),
		"environment": "development",
		"name_hash":   nameHash,
		"ciphertext":  base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		"nonce":       base64.StdEncoding.EncodeToString(amnesia.GenerateNonce()),
	}, rwToken)
	assertStatus(t, resp, http.StatusCreated)
	resp.Body.Close()

	nameHashURL := nameHashToURL(t, nameHash)
	readURLs := []struct{ method, url string }{
		{"GET", fmt.Sprintf("%s/v1/sdk/secrets?project_id=%s&environment=development", ts.URL, projectID)},
		{"GET", fmt.Sprintf("%s/v1/sdk/secrets/%s?project_id=%s&environment=development", ts.URL, nameHashURL, projectID)},
		{"GET", fmt.Sprintf("%s/v1/sdk/secrets/%s/versions?project_id=%s&environment=development", ts.URL, nameHashURL, projectID)},
	}
	bulkBody := jsonBody{
		"project_id":  projectID.String(),
		"environment": "development",
		"name_hashes": []string{nameHash},
	}

	for _, perm := range []string{"create", "update", "delete", "write"} {
		_, writeToken := insertServiceToken(t, projectID, "development", perm, owner, nil)
		for _, ru := range readURLs {
			resp := doReq(t, ru.method, ru.url, nil, writeToken)
			assertStatus(t, resp, http.StatusForbidden)
			resp.Body.Close()
		}
		resp := doReq(t, "POST", ts.URL+"/v1/sdk/secrets/bulk", bulkBody, writeToken)
		assertStatus(t, resp, http.StatusForbidden)
		resp.Body.Close()
	}

	// Legitimate read flow still works.
	_, readToken := insertServiceToken(t, projectID, "development", "read", owner, nil)
	for _, ru := range readURLs {
		resp := doReq(t, ru.method, ru.url, nil, readToken)
		assertStatus(t, resp, http.StatusOK)
		resp.Body.Close()
	}
	resp = doReq(t, "POST", ts.URL+"/v1/sdk/secrets/bulk", bulkBody, readToken)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()
}

// Key grant: a token may only fetch the grant for its own project, and
// only while its creator is still an org member.
func TestTokenAuthz_KeyGrantScope(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	orgID, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	_, otherProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	for _, pid := range []uuid.UUID{projectID, otherProjectID} {
		if _, err := ts.DB.Exec(
			`INSERT INTO project_key_grants (id, project_id, user_id, wrapped_project_vault_key)
			 VALUES ($1, $2, $3, $4)`,
			uuid.New(), pid, owner, amnesia.GenerateKey(),
		); err != nil {
			t.Fatalf("insert key grant: %v", err)
		}
	}

	_, token := insertServiceToken(t, projectID, "development", "read", owner, nil)

	// Other project's grant: forbidden (previously returned the creator's
	// wrapped project vault key for any project ID).
	resp := doReq(t, "GET", ts.URL+"/v1/sdk/projects/"+otherProjectID.String()+"/key-grant", nil, token)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Own project's grant (CLI unlock flow): allowed.
	resp = doReq(t, "GET", ts.URL+"/v1/sdk/projects/"+projectID.String()+"/key-grant", nil, token)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()

	// After the creator is removed from the org, the token loses access.
	removeOrgMember(t, orgID, owner)
	resp = doReq(t, "GET", ts.URL+"/v1/sdk/projects/"+projectID.String()+"/key-grant", nil, token)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()
}

// Vault material + verify: read-only/granular tokens are forbidden (no
// offline PIN brute-force material from a leaked CI token); a read_write
// developer token whose creator is still a member keeps the CLI unlock
// flow working.
func TestTokenAuthz_VaultMaterialRequiresDeveloperToken(t *testing.T) {
	identity := test_util.CreateIdentityUser(t, ts)
	zenvUser := test_util.CreateZenvUser(t, ts.DB, identity.IdentityID, identity.Email)
	orgID, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(identity.IdentityID))
	owner := uuid.MustParse(identity.IdentityID)

	verifyBody := jsonBody{
		"auth_key_hash": base64.StdEncoding.EncodeToString(amnesia.HashAuthKey(zenvUser.AuthKey)),
	}

	for _, perm := range []string{"read", "create", "update", "delete", "write"} {
		_, token := insertServiceToken(t, projectID, "development", perm, owner, nil)
		resp := doReq(t, "GET", ts.URL+"/v1/sdk/vault", nil, token)
		assertStatus(t, resp, http.StatusForbidden)
		resp.Body.Close()

		resp = doReq(t, "POST", ts.URL+"/v1/sdk/vault/verify", verifyBody, token)
		assertStatus(t, resp, http.StatusForbidden)
		resp.Body.Close()
	}

	_, devToken := insertServiceToken(t, projectID, "development", "read_write", owner, nil)
	resp := doReq(t, "GET", ts.URL+"/v1/sdk/vault", nil, devToken)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()

	resp = doReq(t, "POST", ts.URL+"/v1/sdk/vault/verify", verifyBody, devToken)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()

	// Creator removed from the org: even a developer token loses access.
	removeOrgMember(t, orgID, owner)
	resp = doReq(t, "GET", ts.URL+"/v1/sdk/vault", nil, devToken)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()
}

// Project creation via token: read_write only, own org only.
func TestTokenAuthz_CreateProjectForTokenScope(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	orgID, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	otherOrgID, _ := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	body := func(org uuid.UUID) jsonBody {
		return jsonBody{
			"organization_id":           org.String(),
			"name":                      "authz-proj-" + uuid.New().String()[:8],
			"project_salt":              base64.StdEncoding.EncodeToString(amnesia.GenerateSalt()),
			"wrapped_project_dek":       base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
			"wrapped_project_vault_key": base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		}
	}

	_, readToken := insertServiceToken(t, projectID, "development", "read", owner, nil)
	resp := doReq(t, "POST", ts.URL+"/v1/sdk/projects", body(orgID), readToken)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	_, devToken := insertServiceToken(t, projectID, "development", "read_write", owner, nil)

	// Other org (even though the creator is a member): forbidden.
	resp = doReq(t, "POST", ts.URL+"/v1/sdk/projects", body(otherOrgID), devToken)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	// Own org: allowed.
	resp = doReq(t, "POST", ts.URL+"/v1/sdk/projects", body(orgID), devToken)
	assertStatus(t, resp, http.StatusCreated)
	resp.Body.Close()
}

// Project list via token: only the token's own project, only under its org.
func TestTokenAuthz_ListProjectsForTokenScope(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	orgID, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	otherOrgID, _ := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	// Second project in the same org must not leak into the token's list.
	if _, err := ts.DB.Exec(
		`INSERT INTO projects (id, organization_id, name) VALUES ($1, $2, $3)`,
		uuid.New(), orgID, "sibling-"+uuid.New().String()[:8],
	); err != nil {
		t.Fatalf("insert sibling project: %v", err)
	}

	_, token := insertServiceToken(t, projectID, "development", "read", owner, nil)

	resp := doReq(t, "GET", ts.URL+"/v1/sdk/projects?organization_id="+otherOrgID.String(), nil, token)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	resp = doReq(t, "GET", ts.URL+"/v1/sdk/projects?organization_id="+orgID.String(), nil, token)
	assertStatus(t, resp, http.StatusOK)
	var result struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	decodeJSON(t, resp, &result)
	if len(result.Projects) != 1 || result.Projects[0].ID != projectID.String() {
		t.Errorf("token project list = %+v, want only %s", result.Projects, projectID)
	}
}

// A removed creator's retained read_write token must not revoke or list
// same-scope tokens (CodeRabbit review on PR #16); while the creator is
// still a member, both flows work.
func TestTokenAuthz_RemovedCreatorCannotRevokeOrListTokens(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	orgID, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	targetID, _ := insertServiceToken(t, projectID, "development", "read", owner, nil)
	_, devToken := insertServiceToken(t, projectID, "development", "read_write", owner, nil)

	// Legitimate member flows still work.
	resp := doReq(t, "GET", ts.URL+"/v1/sdk/tokens?project_id="+projectID.String(), nil, devToken)
	assertStatus(t, resp, http.StatusOK)
	resp.Body.Close()

	// Creator removed from the org: list and revoke are forbidden, and
	// the target token is not revoked.
	removeOrgMember(t, orgID, owner)

	resp = doReq(t, "GET", ts.URL+"/v1/sdk/tokens?project_id="+projectID.String(), nil, devToken)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	resp = doReq(t, "DELETE", ts.URL+"/v1/sdk/tokens/"+targetID.String(), nil, devToken)
	assertStatus(t, resp, http.StatusForbidden)
	resp.Body.Close()

	var revokedAt interface{}
	if err := ts.DB.QueryRow(
		`SELECT revoked_at FROM service_tokens WHERE id = $1`, targetID,
	).Scan(&revokedAt); err != nil {
		t.Fatalf("check target token: %v", err)
	}
	if revokedAt != nil {
		t.Error("removed creator's token revoked a same-scope token")
	}
}

// Write-only tokens must not obtain stored ciphertext/nonce through the
// metadata PATCH response (CodeRabbit review on PR #16), but the metadata
// update itself still applies; read_write tokens get the full response.
func TestTokenAuthz_WriteOnlyTokenMetadataPatchNoCiphertext(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	_, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	_, rwToken := insertServiceToken(t, projectID, "development", "read_write", owner, nil)
	nameHash := base64.StdEncoding.EncodeToString(amnesia.GenerateKey())
	ciphertext := base64.StdEncoding.EncodeToString(amnesia.GenerateKey())
	nonce := base64.StdEncoding.EncodeToString(amnesia.GenerateNonce())
	resp := doReq(t, "POST", ts.URL+"/v1/sdk/secrets", jsonBody{
		"project_id":  projectID.String(),
		"environment": "development",
		"name_hash":   nameHash,
		"ciphertext":  ciphertext,
		"nonce":       nonce,
	}, rwToken)
	assertStatus(t, resp, http.StatusCreated)
	resp.Body.Close()

	patchURL := fmt.Sprintf("%s/v1/sdk/secrets/%s/metadata?project_id=%s&environment=development",
		ts.URL, nameHashToURL(t, nameHash), projectID)

	for _, perm := range []string{"update", "write"} {
		_, writeToken := insertServiceToken(t, projectID, "development", perm, owner, nil)
		resp := doReq(t, "PATCH", patchURL, jsonBody{"description": "patched by " + perm}, writeToken)
		assertStatus(t, resp, http.StatusOK)
		var result struct {
			Ciphertext string `json:"ciphertext"`
			Nonce      string `json:"nonce"`
			Metadata   struct {
				Description string `json:"description"`
			} `json:"metadata"`
		}
		decodeJSON(t, resp, &result)
		if result.Ciphertext != "" || result.Nonce != "" {
			t.Errorf("%s token received ciphertext/nonce via metadata PATCH", perm)
		}
		if result.Metadata.Description != "patched by "+perm {
			t.Errorf("%s token metadata patch did not apply: %+v", perm, result.Metadata)
		}
	}

	// Legitimate read_write flow still gets the full item.
	resp = doReq(t, "PATCH", patchURL, jsonBody{"description": "patched by read_write"}, rwToken)
	assertStatus(t, resp, http.StatusOK)
	var result struct {
		Ciphertext string `json:"ciphertext"`
		Nonce      string `json:"nonce"`
	}
	decodeJSON(t, resp, &result)
	if result.Ciphertext != ciphertext || result.Nonce != nonce {
		t.Error("read_write token did not receive full secret response")
	}
}

// Write-only tokens must not obtain stored ciphertext/nonce through the
// create or update responses either: both handlers refetch the item after
// writing, so an unfiltered response could disclose another caller's
// ciphertext (CodeRabbit follow-up on PR #16). The writes themselves still
// apply; read_write tokens get the full response.
func TestTokenAuthz_WriteOnlyTokenCreateUpdateNoCiphertext(t *testing.T) {
	_, ownerID := unlockedSession(t, ts)
	_, projectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(ownerID))
	owner := uuid.MustParse(ownerID)

	type secretResp struct {
		Ciphertext string `json:"ciphertext"`
		Nonce      string `json:"nonce"`
		Version    int    `json:"version"`
	}
	create := func(token string) secretResp {
		t.Helper()
		resp := doReq(t, "POST", ts.URL+"/v1/sdk/secrets", jsonBody{
			"project_id":  projectID.String(),
			"environment": "development",
			"name_hash":   base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
			"ciphertext":  base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
			"nonce":       base64.StdEncoding.EncodeToString(amnesia.GenerateNonce()),
		}, token)
		assertStatus(t, resp, http.StatusCreated)
		var result secretResp
		decodeJSON(t, resp, &result)
		return result
	}

	for _, perm := range []string{"create", "write"} {
		_, writeToken := insertServiceToken(t, projectID, "development", perm, owner, nil)
		if result := create(writeToken); result.Ciphertext != "" || result.Nonce != "" {
			t.Errorf("%s token received ciphertext/nonce via create response", perm)
		}
	}

	_, rwToken := insertServiceToken(t, projectID, "development", "read_write", owner, nil)
	if result := create(rwToken); result.Ciphertext == "" || result.Nonce == "" {
		t.Error("read_write token did not receive full secret response on create")
	}

	// Update: seed a secret with read_write, then update as write-only.
	nameHash := base64.StdEncoding.EncodeToString(amnesia.GenerateKey())
	resp := doReq(t, "POST", ts.URL+"/v1/sdk/secrets", jsonBody{
		"project_id":  projectID.String(),
		"environment": "development",
		"name_hash":   nameHash,
		"ciphertext":  base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		"nonce":       base64.StdEncoding.EncodeToString(amnesia.GenerateNonce()),
	}, rwToken)
	assertStatus(t, resp, http.StatusCreated)
	resp.Body.Close()

	updateURL := fmt.Sprintf("%s/v1/sdk/secrets/%s?project_id=%s&environment=development",
		ts.URL, nameHashToURL(t, nameHash), projectID)
	newCiphertext := base64.StdEncoding.EncodeToString(amnesia.GenerateKey())
	newNonce := base64.StdEncoding.EncodeToString(amnesia.GenerateNonce())

	for _, perm := range []string{"update", "write"} {
		_, writeToken := insertServiceToken(t, projectID, "development", perm, owner, nil)
		resp := doReq(t, "PUT", updateURL, jsonBody{
			"ciphertext": newCiphertext,
			"nonce":      newNonce,
		}, writeToken)
		assertStatus(t, resp, http.StatusOK)
		var result secretResp
		decodeJSON(t, resp, &result)
		if result.Ciphertext != "" || result.Nonce != "" {
			t.Errorf("%s token received ciphertext/nonce via update response", perm)
		}
	}

	resp = doReq(t, "PUT", updateURL, jsonBody{
		"ciphertext": newCiphertext,
		"nonce":      newNonce,
	}, rwToken)
	assertStatus(t, resp, http.StatusOK)
	var result secretResp
	decodeJSON(t, resp, &result)
	if result.Ciphertext != newCiphertext || result.Nonce != newNonce {
		t.Error("read_write token did not receive full secret response on update")
	}
}
