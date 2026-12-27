package handler_test

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/api/internal/middleware"
	"github.com/Judeadeniji/zenv-sh/api/internal/test_util"
)

// unlockedSession creates an identity user + zenv user, unlocks the vault in
// Redis, and returns the session token + identity ID.
func unlockedSession(t *testing.T, ts *test_util.TestServer) (sessionToken, identityID string) {
	t.Helper()
	identity := test_util.CreateIdentityUser(t, ts)
	test_util.CreateZenvUser(t, ts.DB, identity.IdentityID, identity.Email)
	idSession := middleware.NewIdentitySession(ts.DB, ts.Redis, ts.AuthClient)
	if err := idSession.SetVaultUnlocked(context.Background(), identity.SessionToken, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatalf("set vault unlocked: %v", err)
	}
	return identity.SessionToken, identity.IdentityID
}

// TestIDOR_ProjectsCrossOrg confirms: an authenticated user who is NOT a member
// of an org can GET another org's project by ID (projects.Get never checks
// membership) and can list that org's projects (projects.List never checks
// membership).
func TestIDOR_ProjectsCrossOrg(t *testing.T) {
	// Victim: org A + project P, victim is admin member.
	_, victimID := unlockedSession(t, ts)
	victimOrgID, victimProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(victimID))

	// Attacker: different user, vault unlocked, NOT a member of victim's org.
	attackerSess, attackerID := unlockedSession(t, ts)
	attackerOrgID, _ := test_util.CreateProject(t, ts.DB, uuid.MustParse(attackerID))

	// Attacker GETs victim's project by ID — must be 403, not 200.
	resp := doReq(t, "GET", ts.URL+"/v1/projects/"+victimProjectID.String(), nil, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)

	// Attacker lists victim's org projects — must be 403, not 200.
	resp = doReq(t, "GET",
		ts.URL+"/v1/projects?organization_id="+victimOrgID.String(), nil, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)

	_ = attackerOrgID
	_ = attackerID
	t.Logf("projects IDOR confirmed blocked: attacker cross-org GET/list returned 403/403")
}

// TestIDOR_TokensCrossProject confirms: an authenticated user can list another
// project's service tokens by project_id (tokens.List never checks membership).
func TestIDOR_TokensCrossProject(t *testing.T) {
	// Victim: org + project P + service token T.
	_, victimID := unlockedSession(t, ts)
	_, victimProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(victimID))
	victimToken := test_util.CreateServiceToken(t, ts.DB, victimProjectID, "development", "read_write")

	// Attacker: different user, vault unlocked, unrelated project.
	attackerSess, attackerID := unlockedSession(t, ts)
	_, attackerProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(attackerID))

	// Attacker lists victim's project tokens — must be 403, not 200.
	resp := doReq(t, "GET",
		ts.URL+"/v1/tokens?project_id="+victimProjectID.String(), nil, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)

	_ = victimToken
	_ = attackerProjectID
	_ = attackerID
	t.Logf("tokens IDOR confirmed blocked: attacker cross-project token list returned 403")
}
