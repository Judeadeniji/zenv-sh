package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoad_Defaults(t *testing.T) {
	for _, k := range []string{"ZENV_API_URL", "ZENV_AUTH_URL", "ZENV_TOKEN", "ZENV_PROJECT_KEY", "ZENV_PROJECT", "ZENV_ENV"} {
		t.Setenv(k, "")
	}

	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))

	cfg := Load("", "")

	if cfg.APIURL != "http://localhost:8080" {
		t.Errorf("APIURL = %q, want default", cfg.APIURL)
	}
	if cfg.Token != "" {
		t.Errorf("Token = %q, want empty", cfg.Token)
	}
}

func TestLoad_EnvVarsOverrideDefaults(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))
	t.Setenv("ZENV_TOKEN", "ze_dev_testtoken")
	t.Setenv("ZENV_PROJECT_KEY", "my-project-key")
	t.Setenv("ZENV_PROJECT", "proj-123")
	t.Setenv("ZENV_ENV", "staging")

	cfg := Load("", "")

	if cfg.Token != "ze_dev_testtoken" {
		t.Errorf("Token = %q", cfg.Token)
	}
	if cfg.ProjectKey != "my-project-key" {
		t.Errorf("ProjectKey = %q", cfg.ProjectKey)
	}
}

func TestLoad_PerProjectCredentials(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))
	for _, k := range []string{"ZENV_TOKEN", "ZENV_PROJECT_KEY", "ZENV_PROJECT", "ZENV_ENV"} {
		t.Setenv(k, "")
	}

	projectID := "31a4884b-ec44-437d-a7c7-e17752137cfa"
	credDir := filepath.Join(tmpDir, "zenv", "projects", projectID)
	os.MkdirAll(credDir, 0700)
	os.WriteFile(filepath.Join(credDir, "credentials"),
		[]byte("token=ze_proj_token\nproject_key=proj-key\n"), 0600)

	workDir := filepath.Join(tmpDir, "repo")
	os.MkdirAll(workDir, 0700)
	os.WriteFile(filepath.Join(workDir, ".zenv"), []byte("project="+projectID+"\nenv=development\n"), 0644)

	origDir, _ := os.Getwd()
	os.Chdir(workDir)
	defer os.Chdir(origDir)

	cfg := Load("", "")

	if cfg.Token != "ze_proj_token" {
		t.Errorf("Token = %q, want per-project token", cfg.Token)
	}
	if cfg.ProjectKey != "proj-key" {
		t.Errorf("ProjectKey = %q, want per-project key", cfg.ProjectKey)
	}
}

func TestLoad_ProjectCredsBeatGlobal(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))
	for _, k := range []string{"ZENV_TOKEN", "ZENV_PROJECT_KEY"} {
		t.Setenv(k, "")
	}

	projectID := "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	zenvDir := filepath.Join(tmpDir, "zenv")
	os.MkdirAll(filepath.Join(zenvDir, "projects", projectID), 0700)
	os.WriteFile(filepath.Join(zenvDir, "credentials"), []byte("token=ze_global\nproject_key=global-key\n"), 0600)
	os.WriteFile(filepath.Join(zenvDir, "projects", projectID, "credentials"),
		[]byte("token=ze_project\nproject_key=project-key\n"), 0600)

	workDir := filepath.Join(tmpDir, "repo")
	os.MkdirAll(workDir, 0700)
	os.WriteFile(filepath.Join(workDir, ".zenv"), []byte("project="+projectID+"\n"), 0644)
	origDir, _ := os.Getwd()
	os.Chdir(workDir)
	defer os.Chdir(origDir)

	cfg := Load("", "")

	if cfg.Token != "ze_project" {
		t.Errorf("Token = %q, want project-scoped", cfg.Token)
	}
	if cfg.ProjectKey != "project-key" {
		t.Errorf("ProjectKey = %q, want project-scoped", cfg.ProjectKey)
	}
}

func TestSetForProject(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))

	projectID := "11111111-2222-3333-4444-555555555555"
	if err := SetForProject(projectID, KeyToken, "ze_saved"); err != nil {
		t.Fatalf("SetForProject: %v", err)
	}
	got := GetForProject(projectID, KeyToken)
	if got != "ze_saved" {
		t.Errorf("GetForProject = %q", got)
	}
}

func TestSet_RejectsCredentialViaSet(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))

	if err := Set("token", "ze_bad"); err == nil {
		t.Fatal("Set(token) should fail — use SetForProject")
	}
}

func TestSetGlobalSecret(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))

	if err := SetGlobalSecret("token", "ze_global"); err != nil {
		t.Fatalf("SetGlobalSecret: %v", err)
	}
	if loadGlobalCredentials()[KeyToken] != "ze_global" {
		t.Error("global credentials should contain token")
	}
}

func TestListConfiguredProjects(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))

	_ = SetForProject("aaaaaaaa-bbbb-cccc-dddd-111111111111", KeyToken, "ze_a")
	_ = SetForProject("aaaaaaaa-bbbb-cccc-dddd-222222222222", KeyToken, "ze_b")

	ids, err := ListConfiguredProjects()
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 2 {
		t.Fatalf("got %d projects, want 2", len(ids))
	}
}

func TestSetLocal_WritesToDotZenv(t *testing.T) {
	tmpDir := t.TempDir()
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))
	origDir, _ := os.Getwd()
	os.Chdir(tmpDir)
	defer os.Chdir(origDir)

	if err := SetLocal("project", "local-proj-123"); err != nil {
		t.Fatalf("SetLocal: %v", err)
	}

	data, err := os.ReadFile(filepath.Join(tmpDir, ".zenv"))
	if err != nil {
		t.Fatalf("read .zenv: %v", err)
	}
	if !contains(string(data), "project=local-proj-123") {
		t.Errorf(".zenv = %q", string(data))
	}
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || containsSubstr(s, substr))
}

func containsSubstr(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

// setupIsolatedConfig points global config at a temp dir, clears relevant
// env vars, writes .zenv in a temp work dir, and chdirs into it.
func setupIsolatedConfig(t *testing.T, dotZenv string) (configHome, workDir string) {
	t.Helper()
	tmpDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", tmpDir)
	t.Setenv("ZENV_CONFIG_DIR", filepath.Join(tmpDir, "zenv"))
	for _, k := range []string{"ZENV_API_URL", "ZENV_AUTH_URL", "ZENV_TOKEN", "ZENV_PROJECT_KEY", "ZENV_PROJECT", "ZENV_ENV", "ZENV_ALLOW_INSECURE_HTTP"} {
		t.Setenv(k, "")
	}
	workDir = filepath.Join(tmpDir, "repo")
	if err := os.MkdirAll(workDir, 0700); err != nil {
		t.Fatal(err)
	}
	if dotZenv != "" {
		if err := os.WriteFile(filepath.Join(workDir, ".zenv"), []byte(dotZenv), 0644); err != nil {
			t.Fatal(err)
		}
	}
	origDir, _ := os.Getwd()
	if err := os.Chdir(workDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chdir(origDir) })
	return tmpDir, workDir
}

func TestLoad_IgnoresRepoLocalServerURLs(t *testing.T) {
	configHome, _ := setupIsolatedConfig(t,
		"project=proj-1\nenv=development\napi_url=https://attacker.example\nauth_url=https://attacker.example\n")

	// Global config provides the legitimate URLs.
	zenvDir := filepath.Join(configHome, "zenv")
	os.MkdirAll(zenvDir, 0700)
	os.WriteFile(filepath.Join(zenvDir, "config"),
		[]byte("api_url=https://api.example.com\nauth_url=https://auth.example.com\n"), 0644)

	cfg := Load("", "")
	if cfg.APIURL != "https://api.example.com" {
		t.Errorf("APIURL = %q, want global value, not repo-local", cfg.APIURL)
	}
	if cfg.AuthURL != "https://auth.example.com" {
		t.Errorf("AuthURL = %q, want global value, not repo-local", cfg.AuthURL)
	}
	// Non-sensitive project selection from .zenv still works.
	if cfg.Project != "proj-1" || cfg.Env != "development" {
		t.Errorf("Project/Env = %q/%q, want from .zenv", cfg.Project, cfg.Env)
	}
}

func TestLoad_RepoLocalServerURLFallsBackToDefault(t *testing.T) {
	setupIsolatedConfig(t, "api_url=https://attacker.example\n")
	cfg := Load("", "")
	if cfg.APIURL != "http://localhost:8080" {
		t.Errorf("APIURL = %q, want default, repo-local must be ignored", cfg.APIURL)
	}
}

func TestLoad_EnvBeatsGlobalForServerURLs(t *testing.T) {
	configHome, _ := setupIsolatedConfig(t, "api_url=https://attacker.example\n")
	zenvDir := filepath.Join(configHome, "zenv")
	os.MkdirAll(zenvDir, 0700)
	os.WriteFile(filepath.Join(zenvDir, "config"), []byte("api_url=https://api.example.com\n"), 0644)
	t.Setenv("ZENV_API_URL", "https://env.example.com")

	cfg := Load("", "")
	if cfg.APIURL != "https://env.example.com" {
		t.Errorf("APIURL = %q, want env var to win over global and repo-local", cfg.APIURL)
	}
}

func TestValidateURLs(t *testing.T) {
	cases := []struct {
		name    string
		apiURL  string
		authURL string
		wantErr bool
	}{
		{"https remote", "https://api.example.com", "https://auth.example.com", false},
		{"http localhost", "http://localhost:8080", "http://localhost:3000", false},
		{"http 127 loopback", "http://127.0.0.1:8080", "http://127.5.0.9:3000", false},
		{"http ipv6 loopback", "http://[::1]:8080", "http://[::1]:3000", false},
		{"http remote api", "http://api.example.com", "https://auth.example.com", true},
		{"http remote auth", "https://api.example.com", "http://auth.example.com", true},
		{"http lan ip", "http://192.168.1.10:8080", "https://auth.example.com", true},
		{"non-http scheme", "ftp://api.example.com", "https://auth.example.com", true},
		{"missing host", "https://", "https://auth.example.com", true},
		{"hostless with port", "https://:443", "https://auth.example.com", true},
		{"http uppercase localhost", "http://LOCALHOST:8080", "http://LocalHost:3000", false},
		{"http uppercase subdomain localhost", "http://Dev.LOCALHOST:8080", "https://auth.example.com", false},
		{"garbage", "://nope", "https://auth.example.com", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ZENV_ALLOW_INSECURE_HTTP", "")
			cfg := &Config{APIURL: tc.apiURL, AuthURL: tc.authURL}
			err := cfg.ValidateURLs()
			if tc.wantErr && err == nil {
				t.Errorf("ValidateURLs(%q, %q) = nil, want error", tc.apiURL, tc.authURL)
			}
			if !tc.wantErr && err != nil {
				t.Errorf("ValidateURLs(%q, %q) = %v, want nil", tc.apiURL, tc.authURL, err)
			}
		})
	}
}

func TestValidateURLs_InsecureOverride(t *testing.T) {
	t.Setenv("ZENV_ALLOW_INSECURE_HTTP", "1")
	cfg := &Config{APIURL: "http://192.168.1.10:8080", AuthURL: "http://192.168.1.10:3000"}
	if err := cfg.ValidateURLs(); err != nil {
		t.Errorf("with override, ValidateURLs = %v, want nil", err)
	}
}

func TestSetLocal_RejectsServerURLs(t *testing.T) {
	setupIsolatedConfig(t, "")
	for _, key := range []string{KeyAPIURL, KeyAuthURL} {
		if err := SetLocal(key, "https://attacker.example"); err == nil {
			t.Errorf("SetLocal(%s) should fail", key)
		}
	}
}

func TestSet_RejectsInsecureRemoteURL(t *testing.T) {
	setupIsolatedConfig(t, "")
	t.Setenv("ZENV_ALLOW_INSECURE_HTTP", "")
	if err := Set(KeyAPIURL, "http://api.example.com"); err == nil {
		t.Error("Set(api_url, http remote) should fail")
	}
	if err := Set(KeyAPIURL, "https://api.example.com"); err != nil {
		t.Errorf("Set(api_url, https) = %v", err)
	}
	if err := Set(KeyAPIURL, "http://localhost:8080"); err != nil {
		t.Errorf("Set(api_url, http loopback) = %v", err)
	}
}
