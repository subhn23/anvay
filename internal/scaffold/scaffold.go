package scaffold

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/subhn23/anvay/internal/config"
	"github.com/subhn23/anvay/internal/store"
)

type Options struct {
	RepoPath       string
	WithMCP        bool
	WithOpenCode   bool
	WithGitIgnore  bool
	WithAgentGuide bool
	RegisterGlobal bool
	Priority       int
	NameOverride   string
}

type Result struct {
	FilesTouched []string
	Config       *config.RepoConfig
}

// Apply initializes and scaffolds harness-agnostic anvay integrations (pi, omp, opencode, claude, agy) in repoPath.
func Apply(opts Options) (*Result, error) {
	abs, err := filepath.Abs(opts.RepoPath)
	if err != nil {
		return nil, err
	}
	res := &Result{}

	// 1. Ensure .anvay/config.yaml
	cfgPath := config.RepoConfigPath(abs)
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		cfg := config.DetectRepoConfig(abs)
		if opts.NameOverride != "" {
			cfg.Project.Name = opts.NameOverride
		}
		if err := config.SaveRepoConfig(abs, cfg); err != nil {
			return nil, err
		}
		res.FilesTouched = append(res.FilesTouched, cfgPath)
		res.Config = cfg
	} else {
		cfg, err := config.LoadRepoConfig(abs)
		if err != nil {
			return nil, err
		}
		res.Config = cfg
	}

	// 2. Ensure SQLite tasks.db
	st, err := store.Open(config.RepoDBPath(abs))
	if err != nil {
		return nil, err
	}
	_ = st.Close()

	// 3. Write .anvay/AGENT_FLOW.md
	if opts.WithAgentGuide {
		guidePath := filepath.Join(config.RepoDir(abs), "AGENT_FLOW.md")
		if err := os.WriteFile(guidePath, []byte(renderAgentFlow(res.Config)), 0o644); err != nil {
			return nil, err
		}
		res.FilesTouched = append(res.FilesTouched, guidePath)
	}

	// 4. Merge .mcp.json (Claude Code, pi MCP, etc.)
	if opts.WithMCP {
		mcpPath := filepath.Join(abs, ".mcp.json")
		if err := mergeDotMCP(mcpPath); err != nil {
			return nil, err
		}
		res.FilesTouched = append(res.FilesTouched, mcpPath)
	}

	// 5. Merge opencode.json (OpenCode MCP integration)
	if opts.WithOpenCode {
		ocPath := filepath.Join(abs, "opencode.json")
		if err := mergeOpenCodeConfig(ocPath); err != nil {
			return nil, err
		}
		res.FilesTouched = append(res.FilesTouched, ocPath)
	}

	// 6. Ensure .gitignore ignores runtime artifacts
	if opts.WithGitIgnore {
		giPath := filepath.Join(abs, ".gitignore")
		if changed, err := ensureGitIgnore(giPath); err != nil {
			return nil, err
		} else if changed {
			res.FilesTouched = append(res.FilesTouched, giPath)
		}
	}

	// 7. Register globally if requested
	if opts.RegisterGlobal {
		name := res.Config.Project.Name
		if opts.NameOverride != "" {
			name = opts.NameOverride
		}
		if err := config.RegisterProject(name, abs, opts.Priority); err != nil {
			return nil, err
		}
	}

	return res, nil
}

func mergeDotMCP(path string) error {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) != "" {
		if err := json.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parse existing %s: %w", path, err)
		}
	}
	servers, ok := root["mcpServers"].(map[string]any)
	if !ok || servers == nil {
		servers = map[string]any{}
	}
	servers["anvay"] = map[string]any{
		"command": "anvay",
		"args":    []string{"mcp", "--dir", "."},
	}
	root["mcpServers"] = servers
	b, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func mergeOpenCodeConfig(path string) error {
	root := map[string]any{}
	if data, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(data)) != "" {
		if err := json.Unmarshal(data, &root); err != nil {
			return fmt.Errorf("parse existing %s: %w", path, err)
		}
	}
	if _, hasSchema := root["$schema"]; !hasSchema {
		root["$schema"] = "https://opencode.ai/config.json"
	}
	mcpMap, ok := root["mcp"].(map[string]any)
	if !ok || mcpMap == nil {
		mcpMap = map[string]any{}
	}
	mcpMap["anvay"] = map[string]any{
		"type":    "local",
		"command": []string{"anvay", "mcp", "--dir", "."},
		"enabled": true,
	}
	root["mcp"] = mcpMap
	b, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

func ensureGitIgnore(path string) (bool, error) {
	existing := ""
	if data, err := os.ReadFile(path); err == nil {
		existing = string(data)
	}
	needed := []string{".anvay/runs/", ".anvay/worktrees/", ".anvay/tasks.db*"}
	var missing []string
	for _, entry := range needed {
		if !strings.Contains(existing, entry) {
			missing = append(missing, entry)
		}
	}
	if len(missing) == 0 {
		return false, nil
	}
	var b strings.Builder
	b.WriteString(strings.TrimRight(existing, "\n"))
	if b.Len() > 0 {
		b.WriteString("\n\n")
	}
	b.WriteString("# anvay runtime artifacts\n")
	for _, m := range missing {
		b.WriteString(m + "\n")
	}
	return true, os.WriteFile(path, []byte(b.String()), 0o644)
}

func renderAgentFlow(cfg *config.RepoConfig) string {
	return fmt.Sprintf(`# Anvay Standard Agent Flow (%s)

This repository uses **anvay** for harness-agnostic, role-isolated TDD across **pi**, **omp**, **opencode**, **claude**, and **agy**.

## Serial Execution Order
1. **Contract** (`+".anvay/contracts/<task-id>.md"+`) — lock interfaces, files, and edge cases first.
2. **Red** — write failing tests only; verify `+"`%s`"+` fails before coding.
3. **Green** — implement minimal code until all deterministic gates pass:
   - Typecheck: `+"`%s`"+`
   - Tests: `+"`%s`"+`
   - Check: `+"`%s`"+`
   - Build: `+"`%s`"+`
4. **Audit** — read-only review of `+"`git diff`"+` against `+"`AGENTS.md`"+` and the locked contract.
5. **Commit** — commit cleanly on `+"`anvay/<task-id>`"+` and record commit SHA + lessons.

## CLI & MCP Usage (For Any Agent)
- Inspect queue: `+"`anvay task list --json`"+` or `+"`anvay task next --json`"+`
- Record module lessons: `+"`anvay lesson add --module <mod> \"...\"`"+`
- MCP server: `+"`anvay mcp --dir .`"+` (configured in `+"`.mcp.json`"+` and `+"`opencode.json`"+`)
`,
		cfg.Project.Name,
		dashIfEmpty(cfg.Gates.TestCmd),
		dashIfEmpty(cfg.Gates.TypecheckCmd),
		dashIfEmpty(cfg.Gates.TestCmd),
		dashIfEmpty(cfg.Gates.CheckCmd),
		dashIfEmpty(cfg.Gates.BuildCmd),
	)
}

func dashIfEmpty(s string) string {
	if strings.TrimSpace(s) == "" {
		return "(none)"
	}
	return s
}
