package commands

import (
	"encoding/base64"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Judeadeniji/zenv-sh/amnesia"
	"github.com/Judeadeniji/zenv-sh/cli/internal/config"
	"github.com/Judeadeniji/zenv-sh/sdk-go/client"
)

var (
	// Version is set at build time via -ldflags.
	Version = "dev"

	flagProject string
	flagEnv     string
	flagVerbose bool

	// Shared across subcommands.
	cfg *config.Config
	api *client.Client
)

func NewRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:     "zenv",
		Short:   "zEnv — zero-knowledge secret manager",
		Long:    "zEnv is a zero-knowledge encrypted vault for storing and sharing sensitive data.\nEven we as the provider cannot read your data.",
		Version: Version,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			// Set log level.
			logLevel := slog.LevelWarn
			if flagVerbose {
				logLevel = slog.LevelDebug
			}
			slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: logLevel})))

			cfg = config.Load(flagProject, flagEnv)
			slog.Debug("config loaded", "project", cfg.Project, "env", cfg.Env, "api", cfg.APIURL)

			// Refuse to send credentials over plaintext HTTP to non-loopback
			// hosts. Local-only commands are exempt: config commands so a
			// bad stored URL can always be fixed with
			// `zenv config set --global`, and commands that make no server
			// request at all (projects init, completion) so a bad URL
			// cannot block work that never touches the network.
			if !isLocalOnlyCommand(cmd) {
				if err := cfg.ValidateURLs(); err != nil {
					return err
				}
			}

			if cfg.Token != "" {
				api = client.New(cfg.APIURL, cfg.Token)
			}
			return nil
		},
		SilenceUsage: true,
	}

	root.PersistentFlags().StringVar(&flagProject, "project", "", "project name or ID")
	root.PersistentFlags().StringVar(&flagEnv, "env", "", "environment: development, staging, production")
	root.PersistentFlags().BoolVarP(&flagVerbose, "verbose", "v", false, "enable debug logging")

	root.AddCommand(newSecretsCmd())
	root.AddCommand(newRunCmd())
	root.AddCommand(newTokensCmd())
	root.AddCommand(newProjectsCmd())
	root.AddCommand(newOrgsCmd())
	root.AddCommand(newEnvCmd())
	root.AddCommand(newCheckCmd())
	root.AddCommand(newLoginCmd())
	root.AddCommand(newUnlockCmd())
	root.AddCommand(newWhoamiCmd())
	root.AddCommand(newConfigCmd())

	return root
}

// isLocalOnlyCommand reports whether cmd makes no server request and so
// must not be blocked by server URL validation.
func isLocalOnlyCommand(cmd *cobra.Command) bool {
	path := cmd.CommandPath()
	switch {
	case path == "zenv projects init":
		return true
	case strings.HasPrefix(path, "zenv config"):
		return true
	case strings.HasPrefix(path, "zenv completion"):
		return true
	}
	return false
}

func requireConfig() error {
	if cfg.Token == "" {
		return fmt.Errorf("not authenticated.\nRun: zenv login\n  or: zenv config set --global token <your-service-token>")
	}
	if cfg.ProjectKey == "" {
		return fmt.Errorf("project key not set for project %s.\nSet ZENV_PROJECT_KEY (CI) or run: zenv unlock\n  or: zenv config set project_key <key>", cfg.Project)
	}
	if cfg.Project == "" {
		return fmt.Errorf("no project specified.\nRun: zenv config set project <project-id>\n  or: zenv projects init")
	}
	if cfg.Env == "" {
		return fmt.Errorf("no environment specified.\nRun: zenv config set env <environment>")
	}
	return validateTokenScope()
}

// validateTokenScope ensures the CLI project/env match the service token scope.
func validateTokenScope() error {
	if api == nil {
		return nil
	}
	info, err := api.Whoami()
	if err != nil {
		return nil
	}
	if info.ProjectID != "" && cfg.Project != "" && info.ProjectID != cfg.Project {
		return fmt.Errorf(
			"project mismatch: token is scoped to %s but CLI is using %s.\nRun: zenv projects init %s\n  or: zenv login",
			info.ProjectID, cfg.Project, info.ProjectID,
		)
	}
	if info.Environment != "" && cfg.Env != "" && info.Environment != cfg.Env {
		return fmt.Errorf(
			"environment mismatch: token is scoped to %s but CLI is using %s.\nRun: zenv config set env %s",
			info.Environment, cfg.Env, info.Environment,
		)
	}
	return nil
}

// getDEKAndHMACKey derives encryption keys from ZENV_PROJECT_KEY.
//
// Flow (matches master plan Section 2.4.3):
// 1. GET /sdk/projects/{id}/crypto → project_salt + wrapped_project_dek
// 2. Argon2id(ZENV_PROJECT_KEY + project_salt) → Project KEK
// 3. AES-256-GCM unwrap(wrapped_dek, Project KEK) → Project DEK
// 4. Project DEK used for encrypt/decrypt + as HMAC key for name hashing
func getDEKAndHMACKey() (dek, hmacKey []byte, err error) {
	// Fetch project crypto from API
	pc, err := api.GetProjectCrypto(cfg.Project)
	if err != nil {
		return nil, nil, fmt.Errorf("fetch project crypto: %w", err)
	}

	// Decode base64 fields
	projectSalt, err := base64Decode(pc.ProjectSalt)
	if err != nil {
		return nil, nil, fmt.Errorf("decode project_salt: %w", err)
	}
	wrappedProjectDEK, err := base64Decode(pc.WrappedProjectDEK)
	if err != nil {
		return nil, nil, fmt.Errorf("decode wrapped_project_dek: %w", err)
	}

	// Derive Project KEK from ZENV_PROJECT_KEY + project salt
	// Project Vault Key always uses passphrase params (it's a random key, not a PIN).
	projectKEK, _ := amnesia.DeriveKeys([]byte(cfg.ProjectKey), projectSalt, amnesia.KeyTypePassphrase)

	// Unwrap Project DEK: first 12 bytes = nonce, rest = ciphertext
	if len(wrappedProjectDEK) < 13 {
		return nil, nil, fmt.Errorf("wrapped project DEK too short")
	}
	nonce := wrappedProjectDEK[:12]
	ciphertext := wrappedProjectDEK[12:]

	projectDEK, err := amnesia.UnwrapKey(ciphertext, nonce, projectKEK)
	if err != nil {
		return nil, nil, fmt.Errorf("unwrap project DEK (wrong ZENV_PROJECT_KEY?): %w", err)
	}

	// DEK used for encrypt/decrypt, also as HMAC key for name hashing
	return projectDEK, projectDEK, nil
}

func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}
