package main

import (
	"github.com/Josepavese/matrix/internal/middleware"
	"github.com/spf13/cobra"
)

var configSetCmd = &cobra.Command{
	Use:   "set <key> <value>",
	Short: "Set a configuration value",
	Example: `  matrix config set provider.openai.key sk-abc123
  matrix config set provider.default openai`,
	Args: cobra.ExactArgs(2),
	Run: func(cmd *cobra.Command, args []string) {
		ensureConfigKeyAllowed(args[0])
		// The pinned launcher policy is a security boundary: an unparsable
		// value is refused at set time instead of silently denying every
		// launcher at run time.
		if args[0] == "agent.terminal_launchers" {
			if _, err := middleware.ParseTerminalLauncherPolicy(args[1]); err != nil {
				exitf("Error: %v", err)
			}
		}
		// The credential delivery pin is a security boundary for the same
		// reason: an unparsable value is refused at set time.
		if args[0] == "agent.credential_env" {
			if _, err := middleware.ParseCredentialEnvPolicy(args[1]); err != nil {
				exitf("Error: %v", err)
			}
		}
		// Operator-pinned MCP bindings are the approval a run selects by
		// name: the field must be one the contract defines and the value must
		// parse, or the setting is refused here instead of mounting nothing
		// at run time with no explanation.
		if err := validateMCPBindingSetting(args[0], args[1]); err != nil {
			exitf("Error: %v", err)
		}

		mgr, cleanup, err := openConfigManager()
		if err != nil {
			exitf("Error: %v", err)
		}
		defer cleanup()

		if err := mgr.Set(args[0], args[1]); err != nil {
			exitf("Failed to set config: %v", err)
		}
		cmd.Printf("✓ config.%s = %s\n", args[0], args[1])
	},
}

func init() {
	configCmd.AddCommand(configSetCmd)
}
