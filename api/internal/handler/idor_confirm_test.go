package handler_test

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/amnesia"
	"github.com/Judeadeniji/zenv-sh/api/internal/test_util"
)

// TestIDOR_SecretsCrossProjectRead confirms the IDOR: a service token scoped to
// project B can read a secret in project A by passing project_id=A in the query.
// The secrets handler trusts the request's project_id and never cross-checks it
// against the authenticated token's project, so it returns 200 instead of 403/404.
func TestIDOR_SecretsCrossProjectRead(t *testing.T) {
	// Victim: org + project A + service token (read_write).
	victim := test_util.CreateIdentityUser(t, ts)
	_ = test_util.CreateZenvUser(t, ts.DB, victim.IdentityID, victim.Email)
	victimOrgID, victimProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(victim.IdentityID))
	victimToken := test_util.CreateServiceToken(t, ts.DB, victimProjectID, "development", "read_write")

	// Victim stores a secret in project A via SDK route.
	nameHash := base64.StdEncoding.EncodeToString(amnesia.GenerateKey())
	ct := base64.StdEncoding.EncodeToString(amnesia.GenerateKey())
	nonce := base64.StdEncoding.EncodeToString(amnesia.GenerateNonce())
	secretBody := jsonBody{
		"project_id":  victimProjectID.String(),
		"environment": "development",
		"name_hash":   nameHash,
		"ciphertext":  ct,
		"nonce":       nonce,
	}
	resp := doReq(t, "POST", ts.URL+"/v1/sdk/secrets", secretBody, victimToken)
	assertStatus(t, resp, http.StatusCreated)

	// Attacker: org + project B + service token (read_write). NOT a member of
	// victim's org, no relationship to project A.
	attacker := test_util.CreateIdentityUser(t, ts)
	_ = test_util.CreateZenvUser(t, ts.DB, attacker.IdentityID, attacker.Email)
	_, attackerProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(attacker.IdentityID))
	attackerToken := test_util.CreateServiceToken(t, ts.DB, attackerProjectID, "development", "read_write")

	// Attacker reads victim's secret by guessing project_id=A. The name hash
	// must be URL-safe base64 to remain a single path segment.
	nameHashURL := nameHashToURL(t, nameHash)
	getURL := fmt.Sprintf("%s/v1/sdk/secrets/%s?project_id=%s&environment=development",
		ts.URL, nameHashURL, victimProjectID)
	resp = doReq(t, "GET", getURL, nil, attackerToken)
	assertStatus(t, resp, http.StatusForbidden)

	// Attacker lists victim's secrets via project_id=A.
	listURL := fmt.Sprintf("%s/v1/sdk/secrets?project_id=%s&environment=development",
		ts.URL, victimProjectID)
	resp = doReq(t, "GET", listURL, nil, attackerToken)
	assertStatus(t, resp, http.StatusForbidden)

	_ = victimOrgID
	_ = attackerProjectID
	t.Logf("IDOR confirmed blocked: attacker cross-project GET/list returned 403/403")
}
