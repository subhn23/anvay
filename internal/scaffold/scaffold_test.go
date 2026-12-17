package scaffold

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestScaffoldMergesExistingConfigsWithoutClobbering(t *testing.T) {
	t.Setenv("ANVAY_CONFIG_DIR", t.TempDir())
	repo := t.TempDir()

	// Existing .mcp.json and opencode.json with prior entries.
	_ = os.WriteFile(filepath.Join(repo, ".mcp.json"), []byte(`{"mcpServers":{"other":{"command":"foo"}}}`), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "opencode.json"), []byte(`{"mcp":{"existing":{"type":"local","command":["bar"]}}}`), 0o644)
	_ = os.WriteFile(filepath.Join(repo, "package.json"), []byte(`{"name":"demo","scripts":{"test":"node --test"}}`), 0o644)

	res, err := Apply(Options{
		RepoPath:       repo,
		WithMCP:        true,
		WithOpenCode:   true,
		WithGitIgnore:  true,
		WithAgentGuide: true,
		RegisterGlobal: true,
	})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if res.Config.Project.Stack != "node-ts" {
		t.Fatalf("expected node-ts, got %s", res.Config.Project.Stack)
	}

	var mcpData map[string]map[string]any
	b, _ := os.ReadFile(filepath.Join(repo, ".mcp.json"))
	_ = json.Unmarshal(b, &mcpData)
	if mcpData["mcpServers"]["other"] == nil || mcpData["mcpServers"]["anvay"] == nil {
		t.Fatalf("expected both other and anvay in .mcp.json: %s", string(b))
	}

	var ocData map[string]map[string]any
	ocB, _ := os.ReadFile(filepath.Join(repo, "opencode.json"))
	_ = json.Unmarshal(ocB, &ocData)
	if ocData["mcp"]["existing"] == nil || ocData["mcp"]["anvay"] == nil {
		t.Fatalf("expected both existing and anvay in opencode.json: %s", string(ocB))
	}

	guide, err := os.ReadFile(filepath.Join(repo, ".anvay", "AGENT_FLOW.md"))
	if err != nil || !strings.Contains(string(guide), "opencode") {
		t.Fatalf("missing AGENT_FLOW.md content")
	}
}
