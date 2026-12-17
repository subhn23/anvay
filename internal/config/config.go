package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	RepoDirName      = ".anvay"
	RepoConfigFile   = "config.yaml"
	RepoDBFile       = "tasks.db"
	ContractsDirName = "contracts"
	RunsDirName      = "runs"
)

// GlobalConfigDir returns the user config directory for anvay.
func GlobalConfigDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("ANVAY_CONFIG_DIR")); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".config", "anvay"), nil
}

// GlobalStateDir returns the runtime state directory for sockets, locks, and logs.
func GlobalStateDir() (string, error) {
	if env := strings.TrimSpace(os.Getenv("ANVAY_STATE_DIR")); env != "" {
		return env, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "anvay"), nil
}

func ProjectsRegistryPath() (string, error) {
	dir, err := GlobalConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "projects.json"), nil
}

func SocketPath() (string, error) {
	dir, err := GlobalStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "anvay.sock"), nil
}

func OllamaLockPath() (string, error) {
	dir, err := GlobalStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "ollama.lock"), nil
}

func DaemonPIDPath() (string, error) {
	dir, err := GlobalStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "daemon.pid"), nil
}

func DaemonLogPath() (string, error) {
	dir, err := GlobalStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "daemon.log"), nil
}

// ProjectEntry represents a registered repository in the global multi-project queue.
type ProjectEntry struct {
	Name     string    `json:"name"`
	Path     string    `json:"path"`
	Enabled  bool      `json:"enabled"`
	Priority int       `json:"priority"`
	AddedAt  time.Time `json:"added_at"`
}

// ProjectsRegistry holds all registered projects for the 24x7 daemon.
type ProjectsRegistry struct {
	Projects []ProjectEntry `json:"projects"`
}

func LoadProjectsRegistry() (*ProjectsRegistry, error) {
	path, err := ProjectsRegistryPath()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &ProjectsRegistry{Projects: []ProjectEntry{}}, nil
		}
		return nil, err
	}
	var reg ProjectsRegistry
	if err := json.Unmarshal(data, &reg); err != nil {
		return nil, fmt.Errorf("parse projects registry: %w", err)
	}
	sortRegistry(&reg)
	return &reg, nil
}

func SaveProjectsRegistry(reg *ProjectsRegistry) error {
	path, err := ProjectsRegistryPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	sortRegistry(reg)
	data, err := json.MarshalIndent(reg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func RegisterProject(name, repoPath string, priority int) error {
	absPath, err := filepath.Abs(repoPath)
	if err != nil {
		return err
	}
	if name == "" {
		name = filepath.Base(absPath)
	}
	reg, err := LoadProjectsRegistry()
	if err != nil {
		return err
	}
	for i, p := range reg.Projects {
		if p.Path == absPath || p.Name == name {
			reg.Projects[i].Name = name
			reg.Projects[i].Path = absPath
			reg.Projects[i].Enabled = true
			if priority > 0 {
				reg.Projects[i].Priority = priority
			}
			return SaveProjectsRegistry(reg)
		}
	}
	if priority <= 0 {
		priority = 10
	}
	reg.Projects = append(reg.Projects, ProjectEntry{
		Name:     name,
		Path:     absPath,
		Enabled:  true,
		Priority: priority,
		AddedAt:  time.Now().UTC(),
	})
	return SaveProjectsRegistry(reg)
}

func SetProjectEnabled(nameOrPath string, enabled bool) error {
	reg, err := LoadProjectsRegistry()
	if err != nil {
		return err
	}
	found := false
	for i, p := range reg.Projects {
		if p.Name == nameOrPath || p.Path == nameOrPath {
			reg.Projects[i].Enabled = enabled
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("project %q not found in registry", nameOrPath)
	}
	return SaveProjectsRegistry(reg)
}

func sortRegistry(reg *ProjectsRegistry) {
	sort.SliceStable(reg.Projects, func(i, j int) bool {
		if reg.Projects[i].Priority != reg.Projects[j].Priority {
			return reg.Projects[i].Priority < reg.Projects[j].Priority
		}
		return reg.Projects[i].Name < reg.Projects[j].Name
	})
}

// StageConfig configures which harness and model runs a pipeline stage.
type StageConfig struct {
	Driver     string   `yaml:"driver" json:"driver"`           // pi | omp | claude | agy | mock
	Model      string   `yaml:"model,omitempty" json:"model"`   // e.g. mimo-v2.6:9b, gemma4:12b-mlx, sonnet
	NumCtx     int      `yaml:"num_ctx,omitempty" json:"num_ctx"`
	TimeoutSec int      `yaml:"timeout_sec" json:"timeout_sec"`
	MaxRetries int      `yaml:"max_retries,omitempty" json:"max_retries"`
	Tools      []string `yaml:"tools,omitempty" json:"tools,omitempty"`
}

// GatesConfig defines deterministic, non-LLM shell checks.
type GatesConfig struct {
	TypecheckCmd string `yaml:"typecheck_cmd,omitempty" json:"typecheck_cmd"`
	TestCmd      string `yaml:"test_cmd" json:"test_cmd"`
	CheckCmd     string `yaml:"check_cmd,omitempty" json:"check_cmd"`
	BuildCmd     string `yaml:"build_cmd,omitempty" json:"build_cmd"`
}

// GitConfig controls branch/worktree isolation and commit behavior.
type GitConfig struct {
	IsolatedBranch bool   `yaml:"isolated_branch" json:"isolated_branch"`
	UseWorktree    bool   `yaml:"use_worktree,omitempty" json:"use_worktree"`
	BaseBranch     string `yaml:"base_branch" json:"base_branch"`
	AutoMerge      bool   `yaml:"auto_merge" json:"auto_merge"`
	CommitPrefix   string `yaml:"commit_prefix,omitempty" json:"commit_prefix"`
}

// HardwareConfig protects local unified memory, context budgets, and unattended execution.
type HardwareConfig struct {
	LockOllama      bool `yaml:"lock_ollama" json:"lock_ollama"`
	MaxLoadedModels int  `yaml:"max_loaded_models" json:"max_loaded_models"`
	PreventSleep    bool `yaml:"prevent_sleep" json:"prevent_sleep"`
	CompressOutput  bool `yaml:"compress_output" json:"compress_output"`
	MaxOutputTokens int  `yaml:"max_output_tokens,omitempty" json:"max_output_tokens"`
}

// StagesConfig maps each role-isolated TDD stage to its driver & model.
type StagesConfig struct {
	Contract StageConfig `yaml:"contract" json:"contract"`
	Red      StageConfig `yaml:"red" json:"red"`
	Green    StageConfig `yaml:"green" json:"green"`
	Audit    StageConfig `yaml:"audit" json:"audit"`
	Commit   StageConfig `yaml:"commit" json:"commit"`
}

// RepoProjectMeta describes the target repository.
type RepoProjectMeta struct {
	Name  string `yaml:"name" json:"name"`
	Stack string `yaml:"stack" json:"stack"`
}

// RepoConfig lives at <repo>/.anvay/config.yaml.
type RepoConfig struct {
	Version  int             `yaml:"version" json:"version"`
	Project  RepoProjectMeta `yaml:"project" json:"project"`
	Anchors  []string        `yaml:"anchors" json:"anchors"`
	Git      GitConfig       `yaml:"git" json:"git"`
	Gates    GatesConfig     `yaml:"gates" json:"gates"`
	Stages   StagesConfig    `yaml:"stages" json:"stages"`
	Hardware HardwareConfig  `yaml:"hardware" json:"hardware"`
}

func RepoDir(repoPath string) string {
	return filepath.Join(repoPath, RepoDirName)
}

func RepoConfigPath(repoPath string) string {
	return filepath.Join(RepoDir(repoPath), RepoConfigFile)
}

func RepoDBPath(repoPath string) string {
	return filepath.Join(RepoDir(repoPath), RepoDBFile)
}

func ContractsDir(repoPath string) string {
	return filepath.Join(RepoDir(repoPath), ContractsDirName)
}

func RunsDir(repoPath string) string {
	return filepath.Join(RepoDir(repoPath), RunsDirName)
}

func LoadRepoConfig(repoPath string) (*RepoConfig, error) {
	p := RepoConfigPath(repoPath)
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	var cfg RepoConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", p, err)
	}
	applyRepoDefaults(&cfg, repoPath)
	return &cfg, nil
}

func SaveRepoConfig(repoPath string, cfg *RepoConfig) error {
	dir := RepoDir(repoPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(ContractsDir(repoPath), 0o755); err != nil {
		return err
	}
	if err := os.MkdirAll(RunsDir(repoPath), 0o755); err != nil {
		return err
	}
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(RepoConfigPath(repoPath), data, 0o644)
}

func applyRepoDefaults(cfg *RepoConfig, repoPath string) {
	if cfg.Version == 0 {
		cfg.Version = 1
	}
	if cfg.Project.Name == "" {
		cfg.Project.Name = filepath.Base(repoPath)
	}
	if cfg.Git.BaseBranch == "" {
		cfg.Git.BaseBranch = "main"
	}
	if cfg.Hardware.MaxLoadedModels == 0 {
		cfg.Hardware.MaxLoadedModels = 1
	}
	if cfg.Hardware.MaxOutputTokens == 0 {
		cfg.Hardware.MaxOutputTokens = 2500
	}
	if cfg.Stages.Contract.TimeoutSec == 0 {
		cfg.Stages.Contract.TimeoutSec = 300
	}
	if cfg.Stages.Red.TimeoutSec == 0 {
		cfg.Stages.Red.TimeoutSec = 360
	}
	if cfg.Stages.Red.MaxRetries == 0 {
		cfg.Stages.Red.MaxRetries = 2
	}
	if cfg.Stages.Green.TimeoutSec == 0 {
		cfg.Stages.Green.TimeoutSec = 480
	}
	if cfg.Stages.Green.MaxRetries == 0 {
		cfg.Stages.Green.MaxRetries = 3
	}
	if cfg.Stages.Audit.TimeoutSec == 0 {
		cfg.Stages.Audit.TimeoutSec = 300
	}
	if cfg.Stages.Audit.MaxRetries == 0 {
		cfg.Stages.Audit.MaxRetries = 2
	}
	if cfg.Stages.Commit.TimeoutSec == 0 {
		cfg.Stages.Commit.TimeoutSec = 120
	}
}

// DetectRepoConfig inspects a repository and builds sensible defaults for its stack & conventions.
func DetectRepoConfig(repoPath string) *RepoConfig {
	abs, err := filepath.Abs(repoPath)
	if err == nil {
		repoPath = abs
	}
	name := filepath.Base(repoPath)

	anchors := []string{}
	for _, candidate := range []string{"AGENTS.md", "CLAUDE.md", "CONVENTIONS.md", "ARCHITECTURAL_OVERVIEW.md", "README.md"} {
		if _, err := os.Stat(filepath.Join(repoPath, candidate)); err == nil {
			anchors = append(anchors, candidate)
		}
	}

	stack := "generic"
	gates := GatesConfig{}

	switch {
	case fileExists(filepath.Join(repoPath, "go.mod")):
		stack = "go"
		gates.TypecheckCmd = "go vet ./..."
		gates.TestCmd = "go test ./..."
		gates.BuildCmd = "go build ./..."
	case fileExists(filepath.Join(repoPath, "pubspec.yaml")):
		stack = "flutter"
		gates.TypecheckCmd = "flutter analyze"
		gates.TestCmd = "flutter test"
	case fileExists(filepath.Join(repoPath, "package.json")):
		stack = "node-ts"
		gates = detectNodeGates(filepath.Join(repoPath, "package.json"))
	case fileExists(filepath.Join(repoPath, "pyproject.toml")) || fileExists(filepath.Join(repoPath, "requirements.txt")):
		stack = "python"
		gates.TestCmd = "pytest"
	}

	cfg := &RepoConfig{
		Version: 1,
		Project: RepoProjectMeta{
			Name:  name,
			Stack: stack,
		},
		Anchors: anchors,
		Git: GitConfig{
			IsolatedBranch: true,
			BaseBranch:     "main",
			AutoMerge:      false,
			CommitPrefix:   "feat",
		},
		Gates: gates,
		Stages: StagesConfig{
			Contract: StageConfig{
				Driver:     "pi",
				Model:      "gemma4:12b-mlx",
				NumCtx:     65536,
				TimeoutSec: 300,
				Tools:      []string{"read", "grep", "find", "ls"},
			},
			Red: StageConfig{
				Driver:     "pi",
				Model:      "mimo-v2.6:9b",
				NumCtx:     65536,
				TimeoutSec: 360,
				MaxRetries: 2,
				Tools:      []string{"read", "write", "edit", "grep", "find", "ls"},
			},
			Green: StageConfig{
				Driver:     "pi",
				Model:      "mimo-v2.6:9b",
				NumCtx:     65536,
				TimeoutSec: 480,
				MaxRetries: 3,
				Tools:      []string{"read", "write", "edit", "bash", "grep", "find", "ls"},
			},
			Audit: StageConfig{
				Driver:     "pi",
				Model:      "gemma4:12b-mlx",
				NumCtx:     65536,
				TimeoutSec: 300,
				MaxRetries: 2,
				Tools:      []string{"read", "grep", "find", "ls"},
			},
			Commit: StageConfig{
				Driver:     "pi",
				Model:      "gemma4:e4b-mlx",
				NumCtx:     16384,
				TimeoutSec: 120,
				Tools:      []string{"read", "grep", "find", "ls"},
			},
		},
		Hardware: HardwareConfig{
			LockOllama:      true,
			MaxLoadedModels: 1,
			PreventSleep:    true,
			CompressOutput:  true,
			MaxOutputTokens: 2500,
		},
	}
	return cfg
}

func detectNodeGates(pkgPath string) GatesConfig {
	gates := GatesConfig{TestCmd: "npm test"}
	data, err := os.ReadFile(pkgPath)
	if err != nil {
		return gates
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err := json.Unmarshal(data, &pkg); err != nil {
		return gates
	}
	if _, ok := pkg.Scripts["typecheck"]; ok {
		gates.TypecheckCmd = "npm run typecheck"
	} else if build, ok := pkg.Scripts["build"]; ok && strings.Contains(build, "tsc") {
		gates.TypecheckCmd = "npx tsc --noEmit"
	}
	if _, ok := pkg.Scripts["check"]; ok {
		gates.CheckCmd = "npm run check"
	}
	if _, ok := pkg.Scripts["test"]; ok {
		gates.TestCmd = "npm test"
	}
	if _, ok := pkg.Scripts["build"]; ok {
		gates.BuildCmd = "npm run build"
	}
	return gates
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
