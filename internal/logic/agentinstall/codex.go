package agentinstall

import (
	"context"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Josepavese/matrix/internal/logic/agentcfg"
	"github.com/Josepavese/matrix/internal/logic/agentlaunch"
	"github.com/Josepavese/matrix/internal/middleware"
)

type Config struct {
	FS      middleware.FS
	Process middleware.Process
	Target  string
	Package string
	Env     []string
}

type npmInstall struct {
	process middleware.Process
	npmPath string
	staging string
	pkg     string
}

func InstallCanonicalCodex(ctx context.Context, cfg Config, register func(agentcfg.Config) error) error {
	nodePath, npmPath, err := runtimes(cfg.Process)
	if err != nil {
		return err
	}
	fmt.Printf("Installing canonical Codex ACP provider '%s' into %s\n", cfg.Package, cfg.Target)
	relativeScript := filepath.Join("node_modules", "@agentclientprotocol", "codex-acp", "dist", "index.js")
	env := agentcfg.UpsertEnv(cfg.Env, agentlaunch.CodexPolicyContractEnv, agentlaunch.CodexPolicyContractV1)
	// This provider's launch contract also carries the configuration keys its
	// wrapper accepts, so a per-run setting is validated against what the
	// installed provider declares instead of against the agent's name.
	env = agentcfg.UpsertEnv(env, agentlaunch.ConfigKeysEnv,
		agentlaunch.ConfigKeyList(agentlaunch.ModelReasoningEffortKey))
	installation := agentcfg.Config{
		Command: nodePath, Args: []string{filepath.Join(cfg.Target, relativeScript)},
		Env: env, Kind: "acp", Transport: "stdio",
	}
	return ReplaceDirectory(cfg.FS, cfg.Target, func(staging string) error {
		if err := installPackage(ctx, npmInstall{process: cfg.Process, npmPath: npmPath, staging: staging, pkg: cfg.Package}); err != nil {
			return err
		}
		if _, err := cfg.FS.Stat(filepath.Join(staging, relativeScript)); err != nil {
			return fmt.Errorf("canonical Codex ACP entrypoint missing after install: %w", err)
		}
		return nil
	}, func() error { return register(installation) })
}

func runtimes(proc middleware.Process) (string, string, error) {
	if proc == nil {
		return "", "", fmt.Errorf("canonical Codex ACP install requires a process provider")
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		return "", "", fmt.Errorf("canonical Codex ACP install requires node: %w", err)
	}
	npmPath, err := exec.LookPath("npm")
	if err != nil {
		return "", "", fmt.Errorf("canonical Codex ACP install requires npm: %w", err)
	}
	return nodePath, npmPath, nil
}

func installPackage(ctx context.Context, install npmInstall) error {
	result, err := install.process.ExecSeparate(ctx, middleware.CommandSpec{
		Runner: install.npmPath, Args: []string{"install", "--prefix", install.staging, "--no-audit", "--no-fund", install.pkg},
	})
	if err != nil {
		return fmt.Errorf("canonical Codex ACP npm install failed: %w", err)
	}
	if result != nil && result.ExitCode == 0 {
		return nil
	}
	detail := "npm returned no result"
	if result != nil {
		detail = trimOutput(string(append(result.Stderr, result.Stdout...)))
	}
	return fmt.Errorf("canonical Codex ACP npm install failed with exit code %d: %s", exitCode(result), detail)
}

func exitCode(result *middleware.ExecResult) int {
	if result == nil {
		return -1
	}
	return result.ExitCode
}

func trimOutput(raw string) string {
	raw = strings.Join(strings.Fields(strings.ReplaceAll(raw, "\x00", "\\0")), " ")
	if len(raw) > 400 {
		raw = raw[:400]
	}
	return raw
}
