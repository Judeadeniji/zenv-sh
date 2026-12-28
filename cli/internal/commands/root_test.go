package commands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A bad (plaintext remote) API URL must not block commands that make no
// server request, and must still block commands that do.
func TestRootCmd_URLValidationExemptions(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))
	t.Setenv("ZENV_API_URL", "http://api.example.com")
	t.Setenv("ZENV_AUTH_URL", "https://auth.example.com")
	t.Setenv("ZENV_ALLOW_INSECURE_HTTP", "")
	t.Setenv("ZENV_TOKEN", "")
	t.Setenv("ZENV_PROJECT", "")
	t.Setenv("ZENV_ENV", "")

	workDir := filepath.Join(tmpDir, "repo")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	origDir, _ := os.Getwd()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(origDir)

	// projects init is local-only: writes .zenv, no API call.
	root := NewRootCmd()
	root.SetArgs([]string{"projects", "init", "proj-123"})
	if err := root.Execute(); err != nil {
		t.Errorf("projects init blocked by URL validation: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(workDir, ".zenv")); err != nil || !strings.Contains(string(data), "project=proj-123") {
		t.Errorf(".zenv not written: %q, %v", data, err)
	}

	// config commands stay exempt so the bad URL can be fixed.
	root = NewRootCmd()
	root.SetArgs([]string{"config", "path"})
	if err := root.Execute(); err != nil {
		t.Errorf("config path blocked by URL validation: %v", err)
	}

	// A server command is still blocked before any request is made.
	root = NewRootCmd()
	root.SetArgs([]string{"secrets", "list"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "plaintext HTTP") {
		t.Errorf("secrets list error = %v, want plaintext HTTP refusal", err)
	}
}
