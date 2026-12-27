package handler_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/api/internal/test_util"
)

// TestIDOR_AuditLogsCrossProject confirms: an authenticated user who is NOT a
// member of an org cannot read that org's audit logs via project_id (finding #7
// in FINDINGS.md).
func TestIDOR_AuditLogsCrossProject(t *testing.T) {
	// Victim: org + project, victim is admin member.
	_, victimID := unlockedSession(t, ts)
	_, victimProjectID := test_util.CreateProject(t, ts.DB, uuid.MustParse(victimID))

	// Attacker: different user, vault unlocked, NOT a member of victim's org.
	attackerSess, attackerID := unlockedSession(t, ts)
	_, _ = test_util.CreateProject(t, ts.DB, uuid.MustParse(attackerID))

	// Attacker lists victim's project audit logs — must be 403, not 200.
	resp := doReq(t, "GET",
		ts.URL+"/v1/audit-logs?project_id="+victimProjectID.String()+"&per_page=10",
		nil, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)

	// Attacker exports victim's project audit logs — must be 403, not 200.
	resp = doReq(t, "GET",
		ts.URL+"/v1/audit-logs/export?project_id="+victimProjectID.String(),
		nil, attackerSess)
	assertStatus(t, resp, http.StatusForbidden)

	_ = attackerID
	t.Logf("audit-logs IDOR confirmed blocked: List/Export returned 403/403")
}
