package handler_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/Judeadeniji/zenv-sh/amnesia"
	"github.com/Judeadeniji/zenv-sh/api/internal/middleware"
	"github.com/Judeadeniji/zenv-sh/api/internal/store/gen/zenv/public/table"
	"github.com/Judeadeniji/zenv-sh/api/internal/test_util"
)

// setupOrgCtx creates an identity user with an unlocked vault and an org where
// the user is an admin. It returns the session token, Better Auth user id,
// vault identity id, and org id.
func setupOrgCtx(t *testing.T) (token string, authUserID, vaultIdentityID, orgID uuid.UUID) {
	t.Helper()
	identity := test_util.CreateIdentityUser(t, ts)
	zenv := test_util.CreateZenvUser(t, ts.DB, identity.IdentityID, identity.Email)

	orgID = uuid.New()
	now := time.Now().UTC()
	_, err := table.Organizations.INSERT(
		table.Organizations.ID,
		table.Organizations.Name,
		table.Organizations.Slug,
		table.Organizations.CreatedAt,
		table.Organizations.OwnerID,
	).VALUES(
		orgID.String(),
		"TestOrg-"+uuid.New().String()[:8],
		"test-org-"+uuid.New().String()[:8],
		now,
		identity.IdentityID,
	).Exec(ts.DB)
	if err != nil {
		t.Fatalf("insert org: %v", err)
	}
	_, err = table.Members.INSERT(
		table.Members.ID,
		table.Members.OrganizationID,
		table.Members.UserID,
		table.Members.Role,
		table.Members.CreatedAt,
	).VALUES(
		uuid.New().String(),
		orgID.String(),
		identity.IdentityID,
		"admin",
		now,
	).Exec(ts.DB)
	if err != nil {
		t.Fatalf("insert org member: %v", err)
	}

	idSession := middleware.NewIdentitySession(ts.DB, ts.Redis, ts.AuthClient)
	if err := idSession.SetVaultUnlocked(context.Background(), identity.SessionToken, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatalf("set vault unlocked: %v", err)
	}
	return identity.SessionToken, uuid.MustParse(identity.IdentityID), zenv.UserID, orgID
}

// addOrgMember creates a new vault-backed user and adds them to orgID with role.
func addOrgMember(t *testing.T, orgID uuid.UUID, role string) (token string, authUserID, vaultIdentityID uuid.UUID) {
	t.Helper()
	identity := test_util.CreateIdentityUser(t, ts)
	zenv := test_util.CreateZenvUser(t, ts.DB, identity.IdentityID, identity.Email)
	_, err := table.Members.INSERT(
		table.Members.ID,
		table.Members.OrganizationID,
		table.Members.UserID,
		table.Members.Role,
		table.Members.CreatedAt,
	).VALUES(
		uuid.New().String(),
		orgID.String(),
		identity.IdentityID,
		role,
		time.Now().UTC(),
	).Exec(ts.DB)
	if err != nil {
		t.Fatalf("insert org member: %v", err)
	}
	idSession := middleware.NewIdentitySession(ts.DB, ts.Redis, ts.AuthClient)
	if err := idSession.SetVaultUnlocked(context.Background(), identity.SessionToken, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatalf("set vault unlocked: %v", err)
	}
	return identity.SessionToken, uuid.MustParse(identity.IdentityID), zenv.UserID
}

type orgKeypairResp struct {
	PublicKey string `json:"public_key"`
	HasGrant  bool   `json:"has_grant"`
}

func TestOrgKeypair_CreateGetAndGrant(t *testing.T) {
	token, authUserID, _, orgID := setupOrgCtx(t)

	orgPub, _, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate org keypair: %v", err)
	}
	wrappedPriv := amnesia.GenerateKey() // server stores opaque wrapped bytes
	createURL := fmt.Sprintf("%s/v1/orgs/%s/keypair", ts.URL, orgID)

	resp := doReq(t, "POST", createURL, map[string]string{
		"public_key":              base64.StdEncoding.EncodeToString(orgPub),
		"wrapped_org_private_key": base64.StdEncoding.EncodeToString(wrappedPriv),
	}, token)
	assertStatus(t, resp, 201)
	var created orgKeypairResp
	decodeJSON(t, resp, &created)
	if created.PublicKey != base64.StdEncoding.EncodeToString(orgPub) || !created.HasGrant {
		t.Fatalf("unexpected create response: %+v", created)
	}

	// Second creation must conflict.
	resp = doReq(t, "POST", createURL, map[string]string{
		"public_key":              base64.StdEncoding.EncodeToString(orgPub),
		"wrapped_org_private_key": base64.StdEncoding.EncodeToString(wrappedPriv),
	}, token)
	assertStatus(t, resp, 409)
	resp.Body.Close()

	// Any member can read the public key, and has_grant reflects their own state.
	memberToken, _, _ := addOrgMember(t, orgID, "member")
	resp = doReq(t, "GET", createURL, nil, memberToken)
	assertStatus(t, resp, 200)
	var got orgKeypairResp
	decodeJSON(t, resp, &got)
	if got.PublicKey != base64.StdEncoding.EncodeToString(orgPub) {
		t.Fatalf("public key mismatch: %+v", got)
	}
	if got.HasGrant {
		t.Fatal("new member should not have an org key grant yet")
	}

	// Member cannot create or distribute org key grants.
	resp = doReq(t, "POST", fmt.Sprintf("%s/v1/orgs/%s/key-grants", ts.URL, orgID), map[string]any{
		"grants": []map[string]string{{
			"user_id":                 authUserID.String(),
			"wrapped_org_private_key": base64.StdEncoding.EncodeToString(wrappedPriv),
		}},
	}, memberToken)
	assertStatus(t, resp, 403)
	resp.Body.Close()

	// Admin lists members and sees public keys + grant state.
	resp = doReq(t, "GET", fmt.Sprintf("%s/v1/orgs/%s/key-grants", ts.URL, orgID), nil, token)
	assertStatus(t, resp, 200)
	var list struct {
		Members []struct {
			UserID    string `json:"user_id"`
			Email     string `json:"email"`
			PublicKey string `json:"public_key"`
			HasGrant  bool   `json:"has_grant"`
		} `json:"members"`
	}
	decodeJSON(t, resp, &list)
	foundGranted := false
	foundUngranted := false
	for _, m := range list.Members {
		if m.UserID == authUserID.String() && m.HasGrant {
			foundGranted = true
		}
		if !m.HasGrant && m.PublicKey != "" {
			foundUngranted = true
		}
	}
	if !foundGranted || !foundUngranted {
		t.Fatalf("expected granted creator and ungranted member, got %+v", list.Members)
	}

}

func TestOrgKeyGrant_DistributeAndFetch(t *testing.T) {
	token, authUserID, _, orgID := setupOrgCtx(t)
	memberToken, memberAuthID, _ := addOrgMember(t, orgID, "member")

	orgPub, _, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate org keypair: %v", err)
	}
	wrappedForCreator := amnesia.GenerateKey()
	resp := doReq(t, "POST", fmt.Sprintf("%s/v1/orgs/%s/keypair", ts.URL, orgID), map[string]string{
		"public_key":              base64.StdEncoding.EncodeToString(orgPub),
		"wrapped_org_private_key": base64.StdEncoding.EncodeToString(wrappedForCreator),
	}, token)
	assertStatus(t, resp, 201)
	resp.Body.Close()

	// Member initially has no org key grant.
	resp = doReq(t, "GET", fmt.Sprintf("%s/v1/orgs/%s/key-grant", ts.URL, orgID), nil, memberToken)
	assertStatus(t, resp, 404)
	resp.Body.Close()

	// Use opaque stand-in bytes; the server never unwraps them.
	wrappedForMember := amnesia.GenerateKey()
	resp = doReq(t, "POST", fmt.Sprintf("%s/v1/orgs/%s/key-grants", ts.URL, orgID), map[string]any{
		"grants": []map[string]string{{
			"user_id":                 memberAuthID.String(),
			"wrapped_org_private_key": base64.StdEncoding.EncodeToString(wrappedForMember),
		}},
	}, token)
	assertStatus(t, resp, 200)
	resp.Body.Close()

	resp = doReq(t, "GET", fmt.Sprintf("%s/v1/orgs/%s/key-grant", ts.URL, orgID), nil, memberToken)
	assertStatus(t, resp, 200)
	var grant struct {
		WrappedOrgPrivateKey string `json:"wrapped_org_private_key"`
	}
	decodeJSON(t, resp, &grant)
	if grant.WrappedOrgPrivateKey != base64.StdEncoding.EncodeToString(wrappedForMember) {
		t.Fatalf("unexpected wrapped org private key: %+v", grant)
	}
	resp.Body.Close()

	// Creator's own grant is still intact.
	resp = doReq(t, "GET", fmt.Sprintf("%s/v1/orgs/%s/key-grant", ts.URL, orgID), nil, token)
	assertStatus(t, resp, 200)
	decodeJSON(t, resp, &grant)
	if grant.WrappedOrgPrivateKey != base64.StdEncoding.EncodeToString(wrappedForCreator) {
		t.Fatalf("creator grant changed: %+v", grant)
	}
	resp.Body.Close()

	// Non-member cannot fetch a grant.
	outsider := test_util.CreateIdentityUser(t, ts)
	test_util.CreateZenvUser(t, ts.DB, outsider.IdentityID, outsider.Email)
	resp = doReq(t, "GET", fmt.Sprintf("%s/v1/orgs/%s/key-grant", ts.URL, orgID), nil, outsider.SessionToken)
	assertStatus(t, resp, 403)
	resp.Body.Close()

	_ = authUserID
}

func TestProjectGrantScopes(t *testing.T) {
	token, _, _, orgID := setupOrgCtx(t)
	memberToken, memberAuthID, _ := addOrgMember(t, orgID, "member")
	ungrantedToken, _, _ := addOrgMember(t, orgID, "member")

	// Org-scoped project creation requires an org keypair.
	createProjectBody := func(name, scope string) map[string]string {
		return map[string]string{
			"organization_id":           orgID.String(),
			"name":                      name,
			"project_salt":              base64.StdEncoding.EncodeToString(amnesia.GenerateSalt()),
			"wrapped_project_dek":       base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
			"wrapped_project_vault_key": base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
			"grant_scope":               scope,
		}
	}
	resp := doReq(t, "POST", ts.URL+"/v1/projects", createProjectBody("org-scoped-early-"+uuid.NewString()[:8], "org"), token)
	assertStatus(t, resp, 409)
	resp.Body.Close()

	// Create org keypair.
	orgPub, _, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate org keypair: %v", err)
	}
	creatorWrapped := amnesia.GenerateKey()
	resp = doReq(t, "POST", fmt.Sprintf("%s/v1/orgs/%s/keypair", ts.URL, orgID), map[string]string{
		"public_key":              base64.StdEncoding.EncodeToString(orgPub),
		"wrapped_org_private_key": base64.StdEncoding.EncodeToString(creatorWrapped),
	}, token)
	assertStatus(t, resp, 201)
	resp.Body.Close()

	// Create an org-scoped project.
	orgWrappedPVK := amnesia.GenerateKey()
	resp = doReq(t, "POST", ts.URL+"/v1/projects", map[string]string{
		"organization_id":           orgID.String(),
		"name":                      "org-scoped-" + uuid.NewString()[:8],
		"project_salt":              base64.StdEncoding.EncodeToString(amnesia.GenerateSalt()),
		"wrapped_project_dek":       base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		"wrapped_project_vault_key": base64.StdEncoding.EncodeToString(orgWrappedPVK),
		"grant_scope":               "org",
	}, token)
	assertStatus(t, resp, 201)
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, resp, &project)
	resp.Body.Close()

	type keyGrant struct {
		WrappedProjectVaultKey string `json:"wrapped_project_vault_key"`
		WrappedOrgPrivateKey   string `json:"wrapped_org_private_key"`
		Scope                  string `json:"scope"`
		OrgID                  string `json:"org_id"`
	}
	grantURL := fmt.Sprintf("%s/v1/projects/%s/key-grant", ts.URL, project.ID)

	// Creator can unwrap the org grant via their org key grant.
	resp = doReq(t, "GET", grantURL, nil, token)
	assertStatus(t, resp, 200)
	var adminGrant keyGrant
	decodeJSON(t, resp, &adminGrant)
	resp.Body.Close()
	if adminGrant.Scope != "org" || adminGrant.OrgID != orgID.String() ||
		adminGrant.WrappedProjectVaultKey != base64.StdEncoding.EncodeToString(orgWrappedPVK) ||
		adminGrant.WrappedOrgPrivateKey != base64.StdEncoding.EncodeToString(creatorWrapped) {
		t.Fatalf("unexpected admin org grant: %+v", adminGrant)
	}

	// A member without an org key grant cannot use the org-scoped PVK.
	resp = doReq(t, "GET", grantURL, nil, memberToken)
	assertStatus(t, resp, 404)
	resp.Body.Close()

	// Members cannot grant access.
	userWrappedPVK := amnesia.GenerateKey()
	resp = doReq(t, "POST", fmt.Sprintf("%s/v1/projects/%s/grants", ts.URL, project.ID), map[string]any{
		"grants": []map[string]string{{
			"user_id":                   memberAuthID.String(),
			"wrapped_project_vault_key": base64.StdEncoding.EncodeToString(userWrappedPVK),
		}},
	}, memberToken)
	assertStatus(t, resp, 403)
	resp.Body.Close()

	// Admin grants a user-scoped fallback grant.
	resp = doReq(t, "POST", fmt.Sprintf("%s/v1/projects/%s/grants", ts.URL, project.ID), map[string]any{
		"grants": []map[string]string{{
			"user_id":                   memberAuthID.String(),
			"wrapped_project_vault_key": base64.StdEncoding.EncodeToString(userWrappedPVK),
		}},
	}, token)
	assertStatus(t, resp, 200)
	resp.Body.Close()

	// Without an org key grant, the user-scoped grant is returned.
	resp = doReq(t, "GET", grantURL, nil, memberToken)
	assertStatus(t, resp, 200)
	var memberGrant keyGrant
	decodeJSON(t, resp, &memberGrant)
	resp.Body.Close()
	if memberGrant.Scope != "user" || memberGrant.WrappedProjectVaultKey != base64.StdEncoding.EncodeToString(userWrappedPVK) {
		t.Fatalf("unexpected fallback user grant: %+v", memberGrant)
	}

	// Once the org private key is granted, the org-scoped grant takes priority.
	memberOrgWrapped := amnesia.GenerateKey()
	resp = doReq(t, "POST", fmt.Sprintf("%s/v1/orgs/%s/key-grants", ts.URL, orgID), map[string]any{
		"grants": []map[string]string{{
			"user_id":                 memberAuthID.String(),
			"wrapped_org_private_key": base64.StdEncoding.EncodeToString(memberOrgWrapped),
		}},
	}, token)
	assertStatus(t, resp, 200)
	resp.Body.Close()

	resp = doReq(t, "GET", grantURL, nil, memberToken)
	assertStatus(t, resp, 200)
	decodeJSON(t, resp, &memberGrant)
	resp.Body.Close()
	if memberGrant.Scope != "org" || memberGrant.OrgID != orgID.String() ||
		memberGrant.WrappedOrgPrivateKey != base64.StdEncoding.EncodeToString(memberOrgWrapped) {
		t.Fatalf("expected org grant after org key distribution, got %+v", memberGrant)
	}

	// ListKeyGrants reflects effective access: member granted (org row + grant),
	// ungranted member false.
	resp = doReq(t, "GET", fmt.Sprintf("%s/v1/projects/%s/key-grants", ts.URL, project.ID), nil, token)
	assertStatus(t, resp, 200)
	var list struct {
		Members []struct {
			UserID   string `json:"user_id"`
			HasGrant bool   `json:"has_grant"`
		} `json:"members"`
	}
	decodeJSON(t, resp, &list)
	resp.Body.Close()
	_ = ungrantedToken
	foundMember := false
	for _, m := range list.Members {
		if m.UserID == memberAuthID.String() {
			foundMember = true
			if !m.HasGrant {
				t.Fatal("expected member with org key grant to have access")
			}
		}
	}
	if !foundMember {
		t.Fatal("member not present in key grants list")
	}
}

func TestCommitRotation_OrgGrant(t *testing.T) {
	token, _, _, orgID := setupOrgCtx(t)

	orgPub, _, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate org keypair: %v", err)
	}
	resp := doReq(t, "POST", fmt.Sprintf("%s/v1/orgs/%s/keypair", ts.URL, orgID), map[string]string{
		"public_key":              base64.StdEncoding.EncodeToString(orgPub),
		"wrapped_org_private_key": base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
	}, token)
	assertStatus(t, resp, 201)
	resp.Body.Close()

	initialOrgWrappedPVK := amnesia.GenerateKey()
	resp = doReq(t, "POST", ts.URL+"/v1/projects", map[string]string{
		"organization_id":           orgID.String(),
		"name":                      "rotate-org-" + uuid.NewString()[:8],
		"project_salt":              base64.StdEncoding.EncodeToString(amnesia.GenerateSalt()),
		"wrapped_project_dek":       base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		"wrapped_project_vault_key": base64.StdEncoding.EncodeToString(initialOrgWrappedPVK),
		"grant_scope":               "org",
	}, token)
	assertStatus(t, resp, 201)
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, resp, &project)
	resp.Body.Close()

	// Start a rotation and commit a fresh org-wrapped PVK.
	startURL := fmt.Sprintf("%s/v1/projects/%s/rotation/start", ts.URL, project.ID)
	resp = doReq(t, "POST", startURL, map[string]int{"total_items": 1}, token)
	assertStatus(t, resp, 201)
	var started struct {
		RotationID string `json:"rotation_id"`
	}
	decodeJSON(t, resp, &started)
	resp.Body.Close()

	newOrgWrappedPVK := amnesia.GenerateKey()
	commitURL := fmt.Sprintf("%s/v1/projects/%s/rotation/%s/commit", ts.URL, project.ID, started.RotationID)
	resp = doReq(t, "POST", commitURL, map[string]any{
		"new_wrapped_project_dek":           base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		"new_project_salt":                  base64.StdEncoding.EncodeToString(amnesia.GenerateSalt()),
		"new_org_wrapped_project_vault_key": base64.StdEncoding.EncodeToString(newOrgWrappedPVK),
		"new_key_grants":                    []any{},
	}, token)
	assertStatus(t, resp, 200)
	resp.Body.Close()

	grantURL := fmt.Sprintf("%s/v1/projects/%s/key-grant", ts.URL, project.ID)
	resp = doReq(t, "GET", grantURL, nil, token)
	assertStatus(t, resp, 200)
	var grant struct {
		WrappedProjectVaultKey string `json:"wrapped_project_vault_key"`
		Scope                  string `json:"scope"`
	}
	decodeJSON(t, resp, &grant)
	resp.Body.Close()
	if grant.Scope != "org" || grant.WrappedProjectVaultKey != base64.StdEncoding.EncodeToString(newOrgWrappedPVK) {
		t.Fatalf("rotation did not update org grant: %+v", grant)
	}

	// A subsequent rotation without an org-wrapped PVK clears the stale org grant.
	resp = doReq(t, "POST", startURL, map[string]int{"total_items": 1}, token)
	assertStatus(t, resp, 201)
	decodeJSON(t, resp, &started)
	resp.Body.Close()

	commitURL = fmt.Sprintf("%s/v1/projects/%s/rotation/%s/commit", ts.URL, project.ID, started.RotationID)
	resp = doReq(t, "POST", commitURL, map[string]any{
		"new_wrapped_project_dek": base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		"new_project_salt":        base64.StdEncoding.EncodeToString(amnesia.GenerateSalt()),
		"new_key_grants":          []any{},
	}, token)
	assertStatus(t, resp, 200)
	resp.Body.Close()

	resp = doReq(t, "GET", grantURL, nil, token)
	assertStatus(t, resp, 404)
	resp.Body.Close()
}
