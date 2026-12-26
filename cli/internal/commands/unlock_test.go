package commands

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/Judeadeniji/zenv-sh/amnesia"
	"github.com/Judeadeniji/zenv-sh/sdk-go/client"
)

func TestUnwrapGrantedProjectVaultKey_UserScope(t *testing.T) {
	userPub, userPriv, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate user keypair: %v", err)
	}
	pvk := amnesia.GenerateKey()

	wrappedPVK, err := amnesia.WrapWithPublicKey(pvk, userPub)
	if err != nil {
		t.Fatalf("wrap project vault key: %v", err)
	}
	grant := &client.KeyGrantResponse{
		WrappedProjectVaultKey: base64.StdEncoding.EncodeToString(wrappedPVK),
		Scope:                  "user",
	}
	got, err := unwrapGrantedProjectVaultKey(grant, userPriv)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}
	if !bytes.Equal(got, pvk) {
		t.Fatalf("project vault key mismatch")
	}
}

func TestUnwrapGrantedProjectVaultKey_OrgScope(t *testing.T) {
	userPub, userPriv, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate user keypair: %v", err)
	}
	orgPub, orgPriv, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate org keypair: %v", err)
	}
	pvk := amnesia.GenerateKey()

	wrappedPVK, err := amnesia.WrapWithPublicKey(pvk, orgPub)
	if err != nil {
		t.Fatalf("wrap project vault key: %v", err)
	}
	wrappedOrgKey, err := amnesia.WrapWithPublicKey(orgPriv, userPub)
	if err != nil {
		t.Fatalf("wrap org private key: %v", err)
	}
	grant := &client.KeyGrantResponse{
		WrappedProjectVaultKey: base64.StdEncoding.EncodeToString(wrappedPVK),
		Scope:                  "org",
		OrgID:                  "org_1",
		WrappedOrgPrivateKey:   base64.StdEncoding.EncodeToString(wrappedOrgKey),
	}
	got, err := unwrapGrantedProjectVaultKey(grant, userPriv)
	if err != nil {
		t.Fatalf("unwrap: %v", err)
	}
	if !bytes.Equal(got, pvk) {
		t.Fatalf("project vault key mismatch")
	}
}

func TestUnwrapGrantedProjectVaultKey_OrgScopeMissingWrappedOrgKey(t *testing.T) {
	_, userPriv, err := amnesia.GenerateKeypair()
	if err != nil {
		t.Fatalf("generate user keypair: %v", err)
	}
	grant := &client.KeyGrantResponse{
		WrappedProjectVaultKey: base64.StdEncoding.EncodeToString(amnesia.GenerateKey()),
		Scope:                  "org",
	}
	if _, err := unwrapGrantedProjectVaultKey(grant, userPriv); err == nil {
		t.Fatal("expected error when org-scoped grant lacks wrapped_org_private_key")
	}
}
