package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDetectRepoConfigNodeTS(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "AGENTS.md"), []byte("# Rules"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{
		"name": "visilearn",
		"scripts": {
			"build": "tsc && vite build",
			"check": "node tools/check.ts",
			"test": "node --test tests/*.test.ts"
		}
	}`), 0o644)

	cfg := DetectRepoConfig(dir)
	if cfg.Project.Stack != "node-ts" {
		t.Fatalf("expected stack node-ts, got %q", cfg.Project.Stack)
	}
	if cfg.Gates.TypecheckCmd != "npx tsc --noEmit" {
		t.Fatalf("unexpected typecheck cmd: %q", cfg.Gates.TypecheckCmd)
	}
	if cfg.Gates.CheckCmd != "npm run check" {
		t.Fatalf("unexpected check cmd: %q", cfg.Gates.CheckCmd)
	}
	if cfg.Gates.TestCmd != "npm test" {
		t.Fatalf("unexpected test cmd: %q", cfg.Gates.TestCmd)
	}
	if len(cfg.Anchors) != 1 || cfg.Anchors[0] != "AGENTS.md" {
		t.Fatalf("expected AGENTS.md anchor, got %v", cfg.Anchors)
	}
}

func TestDetectRepoConfigGoAndFlutter(t *testing.T) {
	goDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module example.com/app\n"), 0o644)
	goCfg := DetectRepoConfig(goDir)
	if goCfg.Project.Stack != "go" || goCfg.Gates.TypecheckCmd != "go vet ./..." {
		t.Fatalf("unexpected go config: %+v", goCfg)
	}

	flDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(flDir, "pubspec.yaml"), []byte("name: app\n"), 0o644)
	flCfg := DetectRepoConfig(flDir)
	if flCfg.Project.Stack != "flutter" || flCfg.Gates.TypecheckCmd != "flutter analyze" {
		t.Fatalf("unexpected flutter config: %+v", flCfg)
	}
}

func TestRegistryRegisterAndToggle(t *testing.T) {
	t.Setenv("ANVAY_CONFIG_DIR", t.TempDir())

	repo := t.TempDir()
	if err := RegisterProject("demo", repo, 5); err != nil {
		t.Fatalf("RegisterProject: %v", err)
	}
	reg, err := LoadProjectsRegistry()
	if err != nil {
		t.Fatalf("LoadProjectsRegistry: %v", err)
	}
	if len(reg.Projects) != 1 || !reg.Projects[0].Enabled || reg.Projects[0].Priority != 5 {
		t.Fatalf("unexpected registry: %+v", reg.Projects)
	}

	if err := SetProjectEnabled("demo", false); err != nil {
		t.Fatalf("SetProjectEnabled: %v", err)
	}
	reg, _ = LoadProjectsRegistry()
	if reg.Projects[0].Enabled {
		t.Fatalf("expected project to be disabled")
	}
}
